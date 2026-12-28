package api

import (
	"net/http"
	"strings"
	"testing"
)

// newNetworkFor creates a network through the API and returns its id.
func newNetworkFor(t *testing.T, env *testEnv, c *http.Client, name string) string {
	t.Helper()
	var created map[string]any
	resp := doJSON(t, c, "POST", env.url("/api/networks"), map[string]any{"name": name})
	decodeBody(t, resp, &created)
	id, _ := created["nwid"].(string)
	if id == "" {
		t.Fatalf("created network has no nwid: %+v", created)
	}
	return id
}

const defaultRules = `# Allow IPv4, ARP and IPv6, drop the rest.
drop
	not ethertype ipv4
	and not ethertype arp
	and not ethertype ipv6
;
accept;
`

func TestRulesSaveAndLoad(t *testing.T) {
	env := newTestEnv(t)
	c := env.loginAs(t, "alice", "alice-password1")
	id := newNetworkFor(t, env, c, "office")

	resp := doJSON(t, c, "PUT", env.url("/api/networks/"+id+"/rules"), map[string]any{"source": defaultRules})
	if resp.StatusCode != http.StatusOK {
		resp.Body.Close()
		t.Fatalf("save: status %d, want 200", resp.StatusCode)
	}
	var saved map[string]any
	decodeBody(t, resp, &saved)

	rules, _ := saved["rules"].([]any)
	if len(rules) != 5 {
		t.Fatalf("saved %d rules, want 5: %+v", len(rules), saved["rules"])
	}
	if saved["generated"] != false {
		t.Errorf("generated = %v, want false (the controller kept the script)", saved["generated"])
	}

	// Loading it back must return the script verbatim, comments and all.
	var loaded map[string]any
	decodeBody(t, doJSON(t, c, "GET", env.url("/api/networks/"+id+"/rules"), nil), &loaded)
	if loaded["source"] != defaultRules {
		t.Errorf("round-tripped source differs:\n got: %q\nwant: %q", loaded["source"], defaultRules)
	}
	if loaded["generated"] != false {
		t.Errorf("generated = %v, want false", loaded["generated"])
	}
}

// TestRulesLoadWithoutStoredSource covers networks whose compiled rules
// exist but whose script does not -- every network migrated from
// another controller, and any controller that drops the field.
func TestRulesLoadWithoutStoredSource(t *testing.T) {
	env := newTestEnv(t)
	c := env.loginAs(t, "alice", "alice-password1")
	id := newNetworkFor(t, env, c, "migrated")

	// Put compiled rules in place the way a migration would, with no
	// accompanying script.
	env.controller.mu.Lock()
	env.controller.networks[id]["rules"] = []any{
		map[string]any{"type": "MATCH_ETHERTYPE", "etherType": float64(2048), "not": true, "or": false},
		map[string]any{"type": "ACTION_DROP"},
		map[string]any{"type": "ACTION_ACCEPT"},
	}
	env.controller.mu.Unlock()

	var loaded map[string]any
	decodeBody(t, doJSON(t, c, "GET", env.url("/api/networks/"+id+"/rules"), nil), &loaded)

	if loaded["generated"] != true {
		t.Errorf("generated = %v, want true", loaded["generated"])
	}
	source, _ := loaded["source"].(string)
	for _, want := range []string{"drop", "not ethertype ipv4", "accept"} {
		if !strings.Contains(source, want) {
			t.Errorf("reconstructed script missing %q:\n%s", want, source)
		}
	}

	// Whatever is handed to the editor has to be something the editor
	// can save again unchanged.
	resp := doJSON(t, c, "PUT", env.url("/api/networks/"+id+"/rules"), map[string]any{"source": source})
	if resp.StatusCode != http.StatusOK {
		resp.Body.Close()
		t.Fatalf("re-saving the reconstructed script: status %d, want 200", resp.StatusCode)
	}
	var resaved map[string]any
	decodeBody(t, resp, &resaved)
	if rules, _ := resaved["rules"].([]any); len(rules) != 3 {
		t.Errorf("re-saved %d rules, want the original 3", len(rules))
	}
}

// TestRulesStoredSourceOutOfDate covers rules changed behind the
// editor's back, e.g. by a script posting to the controller directly.
// The stored script would be a lie, so the editor gets a reconstructed
// one instead.
func TestRulesStoredSourceOutOfDate(t *testing.T) {
	env := newTestEnv(t)
	c := env.loginAs(t, "alice", "alice-password1")
	id := newNetworkFor(t, env, c, "tampered")

	resp := doJSON(t, c, "PUT", env.url("/api/networks/"+id+"/rules"), map[string]any{"source": "accept ethertype arp;\n"})
	resp.Body.Close()

	env.controller.mu.Lock()
	env.controller.networks[id]["rules"] = []any{map[string]any{"type": "ACTION_DROP"}}
	env.controller.mu.Unlock()

	var loaded map[string]any
	decodeBody(t, doJSON(t, c, "GET", env.url("/api/networks/"+id+"/rules"), nil), &loaded)
	if loaded["generated"] != true {
		t.Errorf("generated = %v, want true for a stale stored script", loaded["generated"])
	}
	if source, _ := loaded["source"].(string); !strings.Contains(source, "drop") {
		t.Errorf("source = %q, want it to reflect the rules actually in place", source)
	}
}

func TestRulesSyntaxErrorIsRejected(t *testing.T) {
	env := newTestEnv(t)
	c := env.loginAs(t, "alice", "alice-password1")
	id := newNetworkFor(t, env, c, "office")

	// Save something valid first, so a rejected edit can be shown not
	// to have disturbed it.
	doJSON(t, c, "PUT", env.url("/api/networks/"+id+"/rules"), map[string]any{"source": defaultRules}).Body.Close()

	resp := doJSON(t, c, "PUT", env.url("/api/networks/"+id+"/rules"),
		map[string]any{"source": "accept ethertype ipv4;\n\nallow everything;\n"})
	if resp.StatusCode != http.StatusUnprocessableEntity {
		resp.Body.Close()
		t.Fatalf("status %d, want 422", resp.StatusCode)
	}
	var body map[string]any
	decodeBody(t, resp, &body)

	details, _ := body["details"].(map[string]any)
	if details == nil {
		t.Fatalf("no details in %+v, want a line/column", body)
	}
	if line, _ := details["line"].(float64); line != 3 {
		t.Errorf("reported line %v, want 3", details["line"])
	}

	// The previous rules must still be intact.
	var loaded map[string]any
	decodeBody(t, doJSON(t, c, "GET", env.url("/api/networks/"+id+"/rules"), nil), &loaded)
	if loaded["source"] != defaultRules {
		t.Errorf("a rejected edit changed the stored rules:\n%q", loaded["source"])
	}
}

// TestRulesEmptyScriptIsAllowed documents that clearing the editor is a
// legitimate, if drastic, action: the controller reads an empty rule
// array as "drop everything".
func TestRulesEmptyScriptIsAllowed(t *testing.T) {
	env := newTestEnv(t)
	c := env.loginAs(t, "alice", "alice-password1")
	id := newNetworkFor(t, env, c, "locked-down")

	resp := doJSON(t, c, "PUT", env.url("/api/networks/"+id+"/rules"), map[string]any{"source": ""})
	if resp.StatusCode != http.StatusOK {
		resp.Body.Close()
		t.Fatalf("status %d, want 200", resp.StatusCode)
	}
	var saved map[string]any
	decodeBody(t, resp, &saved)
	if rules, _ := saved["rules"].([]any); len(rules) != 0 {
		t.Errorf("rules = %+v, want an empty array", saved["rules"])
	}
}

func TestRulesAreAudited(t *testing.T) {
	env := newTestEnv(t)
	c := env.loginAs(t, "alice", "alice-password1")
	id := newNetworkFor(t, env, c, "office")

	doJSON(t, c, "PUT", env.url("/api/networks/"+id+"/rules"), map[string]any{"source": defaultRules}).Body.Close()

	var entries []map[string]any
	decodeBody(t, doJSON(t, c, "GET", env.url("/api/activity"), nil), &entries)

	found := false
	for _, e := range entries {
		if e["action"] == "updated flow rules" {
			found = true
			if e["user"] != "alice" {
				t.Errorf("audit user = %v, want alice", e["user"])
			}
			if detail, _ := e["detail"].(string); !strings.Contains(detail, "5 rules") {
				t.Errorf("audit detail = %q, want it to mention 5 rules", detail)
			}
		}
	}
	if !found {
		t.Errorf("no 'updated flow rules' entry in the activity log: %+v", entries)
	}
}

func TestRulesRequireAuth(t *testing.T) {
	env := newTestEnv(t)
	anon := env.client(t)

	for _, tc := range []struct{ method, body string }{
		{"GET", ""},
		{"PUT", `{"source":"accept;"}`},
	} {
		resp := doJSON(t, anon, tc.method, env.url("/api/networks/testnw1/rules"), nil)
		resp.Body.Close()
		if resp.StatusCode != http.StatusUnauthorized {
			t.Errorf("%s without a session: status %d, want 401", tc.method, resp.StatusCode)
		}
	}
}

const commentedRules = `#
# Allow ARP so hosts can find each other.
#
accept
	ethertype arp
;

# Everything that is not IPv4 has no business here.
drop
	not ethertype ipv4
;

accept;   # catch-all, required: the default is drop
`

// TestRulesCommentsSurviveControllerDroppingSource is the whole reason
// ztpanel stores the script itself. A controller that discards
// "rulesSource" would otherwise cost the operator every comment
// explaining why a rule exists, on the very next page load.
func TestRulesCommentsSurviveControllerDroppingSource(t *testing.T) {
	env := newTestEnv(t)
	env.controller.mu.Lock()
	env.controller.dropRulesSource = true
	env.controller.mu.Unlock()

	c := env.loginAs(t, "alice", "alice-password1")
	id := newNetworkFor(t, env, c, "documented")

	resp := doJSON(t, c, "PUT", env.url("/api/networks/"+id+"/rules"), map[string]any{"source": commentedRules})
	if resp.StatusCode != http.StatusOK {
		resp.Body.Close()
		t.Fatalf("save: status %d, want 200", resp.StatusCode)
	}
	resp.Body.Close()

	// Confirm the controller really did drop it, so this test fails if
	// the fake ever stops mimicking that behaviour.
	env.controller.mu.Lock()
	stored, present := env.controller.networks[id]["rulesSource"]
	env.controller.mu.Unlock()
	if present {
		t.Fatalf("fake controller kept rulesSource (%v); this test needs it dropped", stored)
	}

	var loaded map[string]any
	decodeBody(t, doJSON(t, c, "GET", env.url("/api/networks/"+id+"/rules"), nil), &loaded)

	if loaded["generated"] != false {
		t.Errorf("generated = %v, want false: the script was stored by ztpanel", loaded["generated"])
	}
	if loaded["source"] != commentedRules {
		t.Errorf("script changed across a reload\n got: %q\nwant: %q", loaded["source"], commentedRules)
	}
	if rules, _ := loaded["rules"].([]any); len(rules) != 5 {
		t.Errorf("got %d rules, want 5", len(rules))
	}
}

// TestRulesStoredScriptIgnoredWhenRulesChangedElsewhere makes sure the
// stored script is never shown once it stops describing the rules in
// force -- otherwise the editor would quietly misrepresent the policy.
func TestRulesStoredScriptIgnoredWhenRulesChangedElsewhere(t *testing.T) {
	env := newTestEnv(t)
	env.controller.mu.Lock()
	env.controller.dropRulesSource = true
	env.controller.mu.Unlock()

	c := env.loginAs(t, "alice", "alice-password1")
	id := newNetworkFor(t, env, c, "tampered")

	doJSON(t, c, "PUT", env.url("/api/networks/"+id+"/rules"), map[string]any{"source": commentedRules}).Body.Close()

	// Something else rewrites the rules straight on the controller.
	env.controller.mu.Lock()
	env.controller.networks[id]["rules"] = []any{map[string]any{"type": "ACTION_DROP"}}
	env.controller.mu.Unlock()

	var loaded map[string]any
	decodeBody(t, doJSON(t, c, "GET", env.url("/api/networks/"+id+"/rules"), nil), &loaded)

	if loaded["generated"] != true {
		t.Errorf("generated = %v, want true", loaded["generated"])
	}
	source, _ := loaded["source"].(string)
	if strings.Contains(source, "no business here") {
		t.Errorf("stale stored script was shown for rules it no longer describes:\n%s", source)
	}
	if !strings.Contains(source, "drop") {
		t.Errorf("source = %q, want it to reflect the single drop rule in force", source)
	}
}

// TestRulesScriptDroppedWithNetwork keeps a recreated network from
// inheriting rules text written for a different one.
func TestRulesScriptDroppedWithNetwork(t *testing.T) {
	env := newTestEnv(t)
	env.controller.mu.Lock()
	env.controller.dropRulesSource = true
	env.controller.mu.Unlock()

	c := env.loginAs(t, "alice", "alice-password1")
	id := newNetworkFor(t, env, c, "short-lived")

	doJSON(t, c, "PUT", env.url("/api/networks/"+id+"/rules"), map[string]any{"source": commentedRules}).Body.Close()
	doJSON(t, c, "DELETE", env.url("/api/networks/"+id), nil).Body.Close()

	if stored, err := env.server.ruleSources.Get(id); err != nil {
		t.Fatalf("Get: %v", err)
	} else if stored != "" {
		t.Errorf("deleting the network left its script behind: %q", stored)
	}
}

// TestRulesFailedControllerWriteStoresNothing: a script must never
// outlive a write that did not happen, or the editor would show rules
// the network is not enforcing.
func TestRulesFailedControllerWriteStoresNothing(t *testing.T) {
	env := newTestEnv(t)
	c := env.loginAs(t, "alice", "alice-password1")
	id := newNetworkFor(t, env, c, "unreachable")

	env.controller.mu.Lock()
	env.controller.failWrites = true
	env.controller.mu.Unlock()

	resp := doJSON(t, c, "PUT", env.url("/api/networks/"+id+"/rules"), map[string]any{"source": commentedRules})
	resp.Body.Close()
	if resp.StatusCode != http.StatusBadGateway {
		t.Fatalf("status %d, want 502", resp.StatusCode)
	}

	if stored, err := env.server.ruleSources.Get(id); err != nil {
		t.Fatalf("Get: %v", err)
	} else if stored != "" {
		t.Errorf("stored a script for rules the controller never accepted: %q", stored)
	}
}
