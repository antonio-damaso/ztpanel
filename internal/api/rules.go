package api

import (
	"net/http"
	"strconv"

	"github.com/antonio-damaso/ztpanel/internal/zrules"
)

// rulesResponse is what the flow-rules editor loads.
//
// Source is the editable script. The compiled rule array on the
// controller is the authoritative policy; the script is what a person
// wrote to produce it, comments and all. Generated records where Source
// came from -- a stored script, or one reconstructed from the compiled
// rules because no stored script matches them. Reconstructed scripts
// are correct but carry no comments, which is worth saying before
// someone starts editing.
type rulesResponse struct {
	Source    string        `json:"source"`
	Rules     []zrules.Rule `json:"rules"`
	Generated bool          `json:"generated"`
	Error     *zrules.Error `json:"error,omitempty"`
}

func (s *Server) handleGetRules(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")

	net, err := s.zt.GetNetwork(id)
	if err != nil {
		writeError(w, http.StatusNotFound, "network not found")
		return
	}

	rules := rulesFromNetwork(net)
	resp := rulesResponse{Rules: rules}

	// Prefer a script the controller kept itself, since that cannot
	// drift out of sync with the rules next to it. Controllers that
	// drop the field fall back to ztpanel's own copy.
	candidate, _ := net["rulesSource"].(string)
	if candidate == "" {
		stored, err := s.ruleSources.Get(id)
		if err != nil {
			writeError(w, http.StatusInternalServerError, "could not read the stored rules script: "+err.Error())
			return
		}
		candidate = stored
	}

	// A script is only offered for editing if it still compiles to the
	// rules actually in force. Anything else means the rules were
	// changed elsewhere, and showing the old script would misrepresent
	// what the network is doing.
	if candidate != "" {
		if compiled, err := zrules.Compile(candidate); err == nil && sameRules(compiled, rules) {
			resp.Source = candidate
			writeJSON(w, http.StatusOK, resp)
			return
		}
	}

	resp.Source = zrules.Decompile(rules)
	resp.Generated = true
	writeJSON(w, http.StatusOK, resp)
}

type updateRulesRequest struct {
	Source string `json:"source"`
}

// handleUpdateRules compiles the script server-side, writes the
// compiled rules to the controller and keeps the script itself.
//
// Compiling here rather than in the browser is deliberate: the compiled
// array is the network's entire access-control policy, so it has to be
// produced somewhere the operator's browser cannot be talked into
// getting wrong.
func (s *Server) handleUpdateRules(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")

	var req updateRulesRequest
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body")
		return
	}

	rules, err := zrules.Compile(req.Source)
	if err != nil {
		// Hand the position back as structured data so the editor can
		// mark the offending line instead of only printing a message.
		if ze, ok := err.(*zrules.Error); ok {
			writeJSON(w, http.StatusUnprocessableEntity, map[string]any{
				"error":   "the rules script has a syntax error: " + ze.Msg,
				"details": ze,
			})
			return
		}
		writeError(w, http.StatusUnprocessableEntity, "the rules script has a syntax error: "+err.Error())
		return
	}

	// rulesSource is sent as well for the controllers that do keep it;
	// the ones that drop it are the reason for storing it here too.
	net, err := s.zt.UpsertNetwork(id, map[string]any{
		"rules":       rules,
		"rulesSource": req.Source,
	})
	if err != nil {
		writeError(w, http.StatusBadGateway, "could not save flow rules: "+err.Error())
		return
	}

	// Stored after the controller has accepted the rules, so a failed
	// write never leaves a script behind describing rules that were
	// never applied.
	if err := s.ruleSources.Set(id, req.Source); err != nil {
		writeError(w, http.StatusInternalServerError,
			"the flow rules were applied, but the script could not be stored: "+err.Error())
		return
	}

	s.audit.Record(userFromContext(r), "updated flow rules", toString(net["name"])+" ("+id+")", pluralRules(len(rules)))

	writeJSON(w, http.StatusOK, rulesResponse{Source: req.Source, Rules: rulesFromNetwork(net)})
}

// rulesFromNetwork pulls the compiled rule array out of a controller
// network object, which delivers it as []any of map[string]any.
func rulesFromNetwork(net map[string]any) []zrules.Rule {
	raw, _ := net["rules"].([]any)
	rules := make([]zrules.Rule, 0, len(raw))
	for _, r := range raw {
		if m, ok := r.(map[string]any); ok {
			rules = append(rules, m)
		}
	}
	return rules
}

func sameRules(a, b []zrules.Rule) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if len(a[i]) != len(b[i]) {
			return false
		}
		for k, av := range a[i] {
			bv, ok := b[i][k]
			if !ok {
				return false
			}
			// Both sides may have travelled through JSON, so compare
			// numbers by value rather than by Go type.
			an, aNum := numeric(av)
			bn, bNum := numeric(bv)
			switch {
			case aNum && bNum:
				if an != bn {
					return false
				}
			case av != bv:
				return false
			}
		}
	}
	return true
}

func numeric(v any) (float64, bool) {
	switch n := v.(type) {
	case int:
		return float64(n), true
	case int64:
		return float64(n), true
	case float64:
		return n, true
	}
	return 0, false
}

func pluralRules(n int) string {
	if n == 1 {
		return "1 rule"
	}
	return strconv.Itoa(n) + " rules"
}
