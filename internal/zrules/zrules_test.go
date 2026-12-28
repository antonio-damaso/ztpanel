package zrules

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"
)

// compile is a test helper that fails instead of returning an error,
// because most cases here are about the shape of the output.
func compile(t *testing.T, src string) []Rule {
	t.Helper()
	rules, err := Compile(src)
	if err != nil {
		t.Fatalf("Compile(%q): %v", src, err)
	}
	return rules
}

func TestCompileActions(t *testing.T) {
	for _, tc := range []struct {
		src  string
		want Rule
	}{
		{"accept;", Rule{"type": "ACTION_ACCEPT"}},
		{"drop;", Rule{"type": "ACTION_DROP"}},
		{"break;", Rule{"type": "ACTION_BREAK"}},
		{"tee 0 faba0eaf06;", Rule{"type": "ACTION_TEE", "address": "faba0eaf06", "length": 0}},
		{"tee -1 faba0eaf06;", Rule{"type": "ACTION_TEE", "address": "faba0eaf06", "length": -1}},
		{"watch 32 faba0eaf06;", Rule{"type": "ACTION_WATCH", "address": "faba0eaf06", "length": 32}},
		{"redirect faba0eaf06;", Rule{"type": "ACTION_REDIRECT", "address": "faba0eaf06"}},
	} {
		got := compile(t, tc.src)
		if len(got) != 1 {
			t.Errorf("Compile(%q) produced %d rules, want 1", tc.src, len(got))
			continue
		}
		if !reflect.DeepEqual(got[0], tc.want) {
			t.Errorf("Compile(%q)\n got: %v\nwant: %v", tc.src, got[0], tc.want)
		}
	}
}

func TestCompileMatches(t *testing.T) {
	// Every case is a single match plus the trailing accept, so only
	// the match itself is compared.
	for _, tc := range []struct {
		src  string
		want Rule
	}{
		{"ethertype ipv4", Rule{"type": "MATCH_ETHERTYPE", "etherType": 2048, "not": false, "or": false}},
		{"ethertype arp", Rule{"type": "MATCH_ETHERTYPE", "etherType": 2054, "not": false, "or": false}},
		{"ethertype ipv6", Rule{"type": "MATCH_ETHERTYPE", "etherType": 34525, "not": false, "or": false}},
		{"ethertype 2114", Rule{"type": "MATCH_ETHERTYPE", "etherType": 2114, "not": false, "or": false}},
		{"ipprotocol tcp", Rule{"type": "MATCH_IP_PROTOCOL", "ipProtocol": 6, "not": false, "or": false}},
		{"ipprotocol 17", Rule{"type": "MATCH_IP_PROTOCOL", "ipProtocol": 17, "not": false, "or": false}},
		{"ipsrc 10.0.0.0/8", Rule{"type": "MATCH_IPV4_SOURCE", "ip": "10.0.0.0/8", "not": false, "or": false}},
		{"ipdest 10.0.0.0/8", Rule{"type": "MATCH_IPV4_DEST", "ip": "10.0.0.0/8", "not": false, "or": false}},
		{"ipsrc 2001:db8::/32", Rule{"type": "MATCH_IPV6_SOURCE", "ip": "2001:db8::/32", "not": false, "or": false}},
		{"ipdest 2001:db8::/32", Rule{"type": "MATCH_IPV6_DEST", "ip": "2001:db8::/32", "not": false, "or": false}},
		{"sport 80", Rule{"type": "MATCH_IP_SOURCE_PORT_RANGE", "start": 80, "end": 80, "not": false, "or": false}},
		{"dport 1000-2000", Rule{"type": "MATCH_IP_DEST_PORT_RANGE", "start": 1000, "end": 2000, "not": false, "or": false}},
		{"chr multicast", Rule{"type": "MATCH_CHARACTERISTICS", "mask": "4000000000000000", "not": false, "or": false}},
		{"ztsrc faba0eaf06", Rule{"type": "MATCH_SOURCE_ZEROTIER_ADDRESS", "zt": "faba0eaf06", "not": false, "or": false}},
		{"ztdest faba0eaf06", Rule{"type": "MATCH_DEST_ZEROTIER_ADDRESS", "zt": "faba0eaf06", "not": false, "or": false}},
		{"macsrc aa:bb:cc:dd:ee:ff", Rule{"type": "MATCH_MAC_SOURCE", "mac": "aa:bb:cc:dd:ee:ff", "not": false, "or": false}},
		{"icmp 8 0", Rule{"type": "MATCH_ICMP", "icmpType": 8, "icmpCode": 0, "not": false, "or": false}},
		{"iptos 252 0", Rule{"type": "MATCH_IP_TOS", "mask": 252, "start": 0, "end": 0, "not": false, "or": false}},
		{"tand 1000 3", Rule{"type": "MATCH_TAGS_BITWISE_AND", "id": 1000, "value": 3, "not": false, "or": false}},
		{"tseq 1000 42", Rule{"type": "MATCH_TAG_SENDER", "id": 1000, "value": 42, "not": false, "or": false}},
	} {
		got := compile(t, "accept "+tc.src+";")
		if len(got) != 2 {
			t.Errorf("Compile(accept %s;) produced %d rules, want 2", tc.src, len(got))
			continue
		}
		if !reflect.DeepEqual(got[0], tc.want) {
			t.Errorf("match %q\n got: %v\nwant: %v", tc.src, got[0], tc.want)
		}
	}
}

// TestCompileMatchesPrecedeAction pins down the evaluation order the
// rules engine expects: conditions first, then the action they guard.
func TestCompileMatchesPrecedeAction(t *testing.T) {
	got := compile(t, "drop\n\tnot ethertype ipv4\n\tand not ethertype arp\n;")
	types := ruleTypes(got)
	want := []string{"MATCH_ETHERTYPE", "MATCH_ETHERTYPE", "ACTION_DROP"}
	if !reflect.DeepEqual(types, want) {
		t.Fatalf("types = %v, want %v", types, want)
	}
	for i := range 2 {
		if got[i]["not"] != true {
			t.Errorf("rule %d: not = %v, want true", i, got[i]["not"])
		}
		if got[i]["or"] != false {
			t.Errorf("rule %d: or = %v, want false (and)", i, got[i]["or"])
		}
	}
}

func TestCompileAndOr(t *testing.T) {
	got := compile(t, "accept ipprotocol icmp4 or ethertype 2114 or chr multicast;")
	if len(got) != 4 {
		t.Fatalf("got %d rules, want 4", len(got))
	}
	// The leading condition is never an "or": there is nothing before
	// it to be disjunctive with.
	if got[0]["or"] != false {
		t.Errorf("first match or = %v, want false", got[0]["or"])
	}
	for i := 1; i < 3; i++ {
		if got[i]["or"] != true {
			t.Errorf("rule %d: or = %v, want true", i, got[i]["or"])
		}
	}
}

func TestCompileSkipsComments(t *testing.T) {
	src := `
# a leading comment
accept       # trailing comment on the action
	ethertype ipv4   # and on a condition
;
# and one at the end
`
	types := ruleTypes(compile(t, src))
	want := []string{"MATCH_ETHERTYPE", "ACTION_ACCEPT"}
	if !reflect.DeepEqual(types, want) {
		t.Fatalf("types = %v, want %v", types, want)
	}
}

// TestCompileBareActionIsNotTerminal guards the one place this compiler
// deliberately differs from ZeroTier's reference implementation, which
// silently discards every statement after an action that carries no
// match conditions.
func TestCompileBareActionIsNotTerminal(t *testing.T) {
	types := ruleTypes(compile(t, "accept ; drop ; break ;"))
	want := []string{"ACTION_ACCEPT", "ACTION_DROP", "ACTION_BREAK"}
	if !reflect.DeepEqual(types, want) {
		t.Fatalf("types = %v, want %v", types, want)
	}
}

// TestCompileCharacteristicsOr is the second deliberate divergence: the
// reference emits only the last flag of a comma-separated list.
func TestCompileCharacteristicsOr(t *testing.T) {
	got := compile(t, "accept chr inbound,multicast;")
	if mask := got[0]["mask"]; mask != "c000000000000000" {
		t.Errorf("mask = %v, want c000000000000000 (inbound|multicast)", mask)
	}
}

func TestCompileEmptyScript(t *testing.T) {
	for _, src := range []string{"", "   \n\t\n", "# only a comment\n"} {
		got, err := Compile(src)
		if err != nil {
			t.Errorf("Compile(%q): %v", src, err)
			continue
		}
		if len(got) != 0 {
			t.Errorf("Compile(%q) = %v, want no rules", src, got)
		}
		// An empty array must stay an array, not become null: the
		// controller reads "no rules" as "drop everything", and a null
		// would instead leave the existing rules untouched.
		raw, _ := json.Marshal(got)
		if string(raw) != "[]" {
			t.Errorf("Compile(%q) marshals to %s, want []", src, raw)
		}
	}
}

func TestCompileErrors(t *testing.T) {
	for _, tc := range []struct {
		src      string
		wantText string
		wantLine int
	}{
		{"allow;", "unknown action", 1},
		{"accept frobnicate 1;", "unknown match condition", 1},
		{"accept ethertype;", "is missing its", 1},
		{"accept ethertype nonsense;", "unknown ethertype", 1},
		{"accept ethertype ipv4", "not terminated", 1},
		{"accept ethertype ipv4 ethertype arp;", "expected \"and\" or \"or\"", 1},
		{"accept ethertype ipv4 and;", "dangling", 1},
		{"accept sport 70000;", "out of range", 1},
		{"accept dport 200-100;", "ends before it starts", 1},
		{"accept ipsrc 10.0.0.1;", "needs a CIDR", 1},
		{"accept ztsrc xyz;", "10 hex digits", 1},
		{"accept macsrc aa:bb;", "six colon-separated", 1},
		{"accept chr nonsense;", "unknown packet characteristic", 1},
		{"accept random 7;", "between 0.0 and 1.0", 1},
		{"redirect nothex0000;", "hexadecimal", 1},
		{"accept ethertype ipv4;\n\naccept bogus 1;", "unknown match condition", 3},
	} {
		_, err := Compile(tc.src)
		if err == nil {
			t.Errorf("Compile(%q) succeeded, want an error", tc.src)
			continue
		}
		if !strings.Contains(err.Error(), tc.wantText) {
			t.Errorf("Compile(%q) error = %q, want it to mention %q", tc.src, err, tc.wantText)
		}
		var ze *Error
		if ok := asError(err, &ze); !ok {
			t.Errorf("Compile(%q) returned %T, want *zrules.Error", tc.src, err)
			continue
		}
		if ze.Line != tc.wantLine {
			t.Errorf("Compile(%q) reported line %d, want %d", tc.src, ze.Line, tc.wantLine)
		}
	}
}

func TestDecompileRoundTrip(t *testing.T) {
	for _, src := range []string{
		"accept ethertype arp;\n",
		"drop\n\tnot ethertype ipv4\n\tand not ethertype arp\n\tand not ethertype ipv6\n;\naccept;\n",
		"accept\n\tipprotocol udp\n\tand sport 67\n\tand dport 68\n;\n",
		"accept\n\tipsrc 10.11.0.0/16\n\tor ipdest 10.11.0.0/16\n;\ndrop;\n",
		"accept\n\tipprotocol tcp\n\tand dport 49152-65535\n;\n",
		"tee 0 faba0eaf06\n\tchr multicast\n;\naccept;\n",
		"accept\n\tipsrc 2001:db8::/32\n\tand not icmp 8 0\n;\n",
		"accept\n\ttand 1000 3\n\tor tseq 1000 42\n;\n",
	} {
		first := compile(t, src)
		again, err := Compile(Decompile(first))
		if err != nil {
			t.Errorf("recompiling Decompile(%q): %v\n%s", src, err, Decompile(first))
			continue
		}
		if !reflect.DeepEqual(first, again) {
			t.Errorf("round-trip changed %q\n first: %v\n again: %v\n via:\n%s", src, first, again, Decompile(first))
		}
	}
}

// TestDecompileFromControllerJSON exercises the path that matters in
// production: rules arriving as decoded JSON, where every number is a
// float64 rather than an int.
func TestDecompileFromControllerJSON(t *testing.T) {
	raw := `[
		{"type":"MATCH_ETHERTYPE","etherType":2048,"not":true,"or":false},
		{"type":"ACTION_DROP"},
		{"type":"ACTION_ACCEPT"}
	]`
	var rules []Rule
	if err := json.Unmarshal([]byte(raw), &rules); err != nil {
		t.Fatal(err)
	}
	got := Decompile(rules)
	for _, want := range []string{"drop", "not ethertype ipv4", "accept"} {
		if !strings.Contains(got, want) {
			t.Errorf("Decompile output missing %q:\n%s", want, got)
		}
	}
	if _, err := Compile(got); err != nil {
		t.Errorf("Decompile produced something that will not compile: %v\n%s", err, got)
	}
}

// TestDecompileOrphanMatches makes sure conditions with no action are
// surfaced as a comment rather than vanishing, since they can never
// fire and are almost always a mistake worth seeing.
func TestDecompileOrphanMatches(t *testing.T) {
	got := Decompile([]Rule{{"type": "MATCH_ETHERTYPE", "etherType": 2048, "not": false, "or": false}})
	if !strings.Contains(got, "WARNING") {
		t.Errorf("Decompile of a dangling match = %q, want a warning", got)
	}
}

func ruleTypes(rules []Rule) []string {
	out := make([]string, 0, len(rules))
	for _, r := range rules {
		out = append(out, r["type"].(string))
	}
	return out
}

// asError is errors.As, spelled out to keep the import list short.
func asError(err error, target **Error) bool {
	if e, ok := err.(*Error); ok {
		*target = e
		return true
	}
	return false
}
