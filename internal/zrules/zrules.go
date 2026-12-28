// Package zrules compiles ZeroTier flow-rule scripts into the rule
// array the controller stores, and renders a stored rule array back
// into a readable script.
//
// The controller only ever persists the compiled form: a flat list of
// match objects, each terminated by an action. That list is faithful
// but unreadable, so a rules editor needs both directions -- compile
// what the operator typed, and decompile what is already on the wire
// so there is something to edit in the first place.
//
// This is an independent implementation written against ZeroTier's
// documented rules syntax and the observable input/output behaviour of
// a controller. It deliberately shares no code with ZeroTier's own
// GPL-2.0 rule compiler, so that ztpanel can stay MIT-licensed.
//
// Two places where this implementation knowingly differs from the
// reference compiler, in both cases because the reference is wrong:
//
//   - "chr a,b" ORs the flag masks together, as documented. The
//     reference emits only the last flag.
//   - MAC addresses round-trip unchanged. The reference mangles them
//     ("aa:bb:cc:dd:ee:ff" becomes "aa:b:b:c:c:d:d:e:").
package zrules

import (
	"fmt"
	"sort"
	"strconv"
	"strings"
)

// Rule is one entry of the controller's compiled rule array. Actions
// carry only a type; matches additionally carry "not"/"or" and their
// own payload fields.
type Rule = map[string]any

// ---- name tables -------------------------------------------------
//
// Values verified against a controller rather than taken on trust;
// they are protocol constants, not design choices.

var etherTypes = map[string]int{
	"ipv4": 2048, "arp": 2054, "wol": 2114, "rarp": 32821,
	"atalk": 32923, "aarp": 33011, "ipx_a": 33079, "ipx_b": 33080,
	"ipv6": 34525,
}

var ipProtocols = map[string]int{
	"icmp4": 1, "igmp": 2, "tcp": 6, "udp": 17, "esp": 50,
	"ah": 51, "icmpv6": 58, "icmp6": 58, "sctp": 132,
}

// characteristics are the packet-characteristic bits matched by "chr".
var characteristics = map[string]uint64{
	"inbound":   0x8000000000000000,
	"multicast": 0x4000000000000000,
	"broadcast": 0x2000000000000000,
	"ipauth":    0x1000000000000000,
	"macauth":   0x0800000000000000,
	"tcp_fin":   0x0000000000000001,
	"tcp_syn":   0x0000000000000002,
	"tcp_rst":   0x0000000000000004,
	"tcp_psh":   0x0000000000000008,
	"tcp_ack":   0x0000000000000010,
	"tcp_urg":   0x0000000000000020,
	"tcp_ece":   0x0000000000000040,
	"tcp_cwr":   0x0000000000000080,
	"tcp_ns":    0x0000000000000100,
	"tcp_rs2":   0x0000000000000200,
	"tcp_rs1":   0x0000000000000400,
	"tcp_rs0":   0x0000000000000800,
}

// ---- errors ------------------------------------------------------

// Error carries the position of a syntax problem so the editor can
// point the operator at the offending line instead of just refusing.
type Error struct {
	Line int    `json:"line"`
	Col  int    `json:"col"`
	Msg  string `json:"message"`
}

func (e *Error) Error() string {
	return fmt.Sprintf("line %d, column %d: %s", e.Line, e.Col, e.Msg)
}

// ---- tokenizer ---------------------------------------------------

type token struct {
	text string
	line int
	col  int
}

// tokenize splits the script into words, dropping "#" comments and
// treating ";" as a word of its own so a statement can be terminated
// without surrounding whitespace.
func tokenize(src string) []token {
	var out []token
	for lineNo, line := range strings.Split(src, "\n") {
		if i := strings.IndexByte(line, '#'); i >= 0 {
			line = line[:i]
		}
		col, cur := 0, strings.Builder{}
		flush := func(end int) {
			if cur.Len() > 0 {
				out = append(out, token{cur.String(), lineNo + 1, end - cur.Len() + 1})
				cur.Reset()
			}
			_ = col
		}
		for i, r := range line {
			switch {
			case r == ';':
				flush(i)
				out = append(out, token{";", lineNo + 1, i + 1})
			case r == ' ' || r == '\t' || r == '\r':
				flush(i)
			default:
				cur.WriteRune(r)
			}
		}
		flush(len(line))
	}
	return out
}

// ---- parser ------------------------------------------------------

type parser struct {
	toks []token
	pos  int
}

func (p *parser) peek() (token, bool) {
	if p.pos >= len(p.toks) {
		return token{}, false
	}
	return p.toks[p.pos], true
}

func (p *parser) next() (token, bool) {
	t, ok := p.peek()
	if ok {
		p.pos++
	}
	return t, ok
}

func (p *parser) errAt(t token, format string, args ...any) *Error {
	return &Error{Line: t.line, Col: t.col, Msg: fmt.Sprintf(format, args...)}
}

// argument fetches the next token as an argument to a match or action,
// refusing to swallow a ";" that actually terminates the statement.
func (p *parser) argument(owner token, what string) (token, *Error) {
	t, ok := p.next()
	if !ok || t.text == ";" {
		return token{}, p.errAt(owner, "%q is missing its %s", owner.text, what)
	}
	return t, nil
}

// Compile turns a rules script into the controller's compiled rule
// array. An empty script compiles to an empty array, which the rules
// engine treats as "drop everything" -- that is the controller's
// semantics, not an error, so callers that mean "allow all" must say
// so explicitly with "accept;".
func Compile(src string) ([]Rule, error) {
	p := &parser{toks: tokenize(src)}
	out := []Rule{}

	for {
		start, ok := p.peek()
		if !ok {
			break
		}
		if start.text == ";" {
			p.next() // stray terminator, e.g. a trailing ";;"
			continue
		}

		matches, action, err := p.statement()
		if err != nil {
			return nil, err
		}
		out = append(out, matches...)
		out = append(out, action)
	}
	return out, nil
}

// statement parses "<action> [[not] match [(and|or) [not] match]...] ;"
// and returns the matches followed by the action, which is the order
// the rules engine evaluates them in.
func (p *parser) statement() ([]Rule, Rule, *Error) {
	head, _ := p.next()
	action, err := p.action(head)
	if err != nil {
		return nil, nil, err
	}

	var matches []Rule
	first := true
	for {
		t, ok := p.next()
		if !ok {
			return nil, nil, p.errAt(head, "statement starting with %q is not terminated by %q", head.text, ";")
		}
		if t.text == ";" {
			return matches, action, nil
		}

		or := false
		if !first {
			switch strings.ToLower(t.text) {
			case "and":
				or = false
			case "or":
				or = true
			default:
				return nil, nil, p.errAt(t, "expected %q or %q between match conditions, found %q", "and", "or", t.text)
			}
			if t, ok = p.next(); !ok || t.text == ";" {
				return nil, nil, p.errAt(head, "dangling %q with no match condition after it", "and/or")
			}
		}

		not := false
		if strings.EqualFold(t.text, "not") {
			not = true
			if t, ok = p.next(); !ok || t.text == ";" {
				return nil, nil, p.errAt(head, "dangling %q with no match condition after it", "not")
			}
		}

		m, err := p.match(t)
		if err != nil {
			return nil, nil, err
		}
		m["not"] = not
		m["or"] = or
		matches = append(matches, m)
		first = false
	}
}

func (p *parser) action(t token) (Rule, *Error) {
	switch strings.ToLower(t.text) {
	case "accept":
		return Rule{"type": "ACTION_ACCEPT"}, nil
	case "drop":
		return Rule{"type": "ACTION_DROP"}, nil
	case "break":
		return Rule{"type": "ACTION_BREAK"}, nil

	case "tee", "watch":
		// "tee <length> <address>": length -1 means the whole packet.
		lenTok, err := p.argument(t, "packet length")
		if err != nil {
			return nil, err
		}
		length, convErr := strconv.Atoi(lenTok.text)
		if convErr != nil {
			return nil, p.errAt(lenTok, "packet length must be a number, found %q", lenTok.text)
		}
		addrTok, err := p.argument(t, "ZeroTier address")
		if err != nil {
			return nil, err
		}
		addr, err := p.ztAddress(addrTok)
		if err != nil {
			return nil, err
		}
		typ := "ACTION_TEE"
		if strings.EqualFold(t.text, "watch") {
			typ = "ACTION_WATCH"
		}
		return Rule{"type": typ, "address": addr, "length": length}, nil

	case "redirect":
		addrTok, err := p.argument(t, "ZeroTier address")
		if err != nil {
			return nil, err
		}
		addr, err := p.ztAddress(addrTok)
		if err != nil {
			return nil, err
		}
		return Rule{"type": "ACTION_REDIRECT", "address": addr}, nil
	}
	return nil, p.errAt(t, "unknown action %q (expected accept, drop, break, tee, watch or redirect)", t.text)
}

func (p *parser) match(t token) (Rule, *Error) {
	name := strings.ToLower(t.text)
	switch name {
	case "ethertype":
		arg, err := p.argument(t, "ethertype")
		if err != nil {
			return nil, err
		}
		v, err := p.namedOrNumber(arg, etherTypes, 0, 0xffff, "ethertype")
		if err != nil {
			return nil, err
		}
		return Rule{"type": "MATCH_ETHERTYPE", "etherType": v}, nil

	case "ipprotocol":
		arg, err := p.argument(t, "IP protocol")
		if err != nil {
			return nil, err
		}
		v, err := p.namedOrNumber(arg, ipProtocols, 0, 0xff, "IP protocol")
		if err != nil {
			return nil, err
		}
		return Rule{"type": "MATCH_IP_PROTOCOL", "ipProtocol": v}, nil

	case "ipsrc", "ipdest":
		arg, err := p.argument(t, "CIDR network")
		if err != nil {
			return nil, err
		}
		if !strings.Contains(arg.text, "/") {
			return nil, p.errAt(arg, "%q needs a CIDR network such as 10.0.0.0/8, found %q", name, arg.text)
		}
		// IPv4 and IPv6 are distinct rule types; the address family is
		// implied by the literal rather than spelled out in the script.
		family := "IPV4"
		if strings.Contains(arg.text, ":") {
			family = "IPV6"
		}
		dir := "SOURCE"
		if name == "ipdest" {
			dir = "DEST"
		}
		return Rule{"type": "MATCH_" + family + "_" + dir, "ip": arg.text}, nil

	case "sport", "dport":
		arg, err := p.argument(t, "port or port range")
		if err != nil {
			return nil, err
		}
		lo, hi, err := p.portRange(arg)
		if err != nil {
			return nil, err
		}
		dir := "SOURCE"
		if name == "dport" {
			dir = "DEST"
		}
		return Rule{"type": "MATCH_IP_" + dir + "_PORT_RANGE", "start": lo, "end": hi}, nil

	case "chr":
		arg, err := p.argument(t, "characteristic flags")
		if err != nil {
			return nil, err
		}
		var mask uint64
		for _, flag := range strings.Split(arg.text, ",") {
			flag = strings.ToLower(strings.TrimSpace(flag))
			if flag == "" {
				continue
			}
			bit, ok := characteristics[flag]
			if !ok {
				return nil, p.errAt(arg, "unknown packet characteristic %q", flag)
			}
			mask |= bit
		}
		return Rule{"type": "MATCH_CHARACTERISTICS", "mask": fmt.Sprintf("%016x", mask)}, nil

	case "ztsrc", "ztdest":
		arg, err := p.argument(t, "ZeroTier address")
		if err != nil {
			return nil, err
		}
		addr, err := p.ztAddress(arg)
		if err != nil {
			return nil, err
		}
		dir := "SOURCE"
		if name == "ztdest" {
			dir = "DEST"
		}
		return Rule{"type": "MATCH_" + dir + "_ZEROTIER_ADDRESS", "zt": addr}, nil

	case "macsrc", "macdest":
		arg, err := p.argument(t, "MAC address")
		if err != nil {
			return nil, err
		}
		mac, err := p.macAddress(arg)
		if err != nil {
			return nil, err
		}
		dir := "SOURCE"
		if name == "macdest" {
			dir = "DEST"
		}
		return Rule{"type": "MATCH_MAC_" + dir, "mac": mac}, nil

	case "icmp":
		typeTok, err := p.argument(t, "ICMP type")
		if err != nil {
			return nil, err
		}
		icmpType, err := p.number(typeTok, 0, 0xff, "ICMP type")
		if err != nil {
			return nil, err
		}
		codeTok, err := p.argument(t, "ICMP code")
		if err != nil {
			return nil, err
		}
		icmpCode, err := p.number(codeTok, 0, 0xff, "ICMP code")
		if err != nil {
			return nil, err
		}
		return Rule{"type": "MATCH_ICMP", "icmpType": icmpType, "icmpCode": icmpCode}, nil

	case "iptos":
		maskTok, err := p.argument(t, "TOS mask")
		if err != nil {
			return nil, err
		}
		mask, err := p.number(maskTok, 0, 0xff, "TOS mask")
		if err != nil {
			return nil, err
		}
		rangeTok, err := p.argument(t, "TOS value or range")
		if err != nil {
			return nil, err
		}
		lo, hi, err := p.portRange(rangeTok)
		if err != nil {
			return nil, err
		}
		return Rule{"type": "MATCH_IP_TOS", "mask": mask, "start": lo, "end": hi}, nil

	case "random":
		arg, err := p.argument(t, "probability")
		if err != nil {
			return nil, err
		}
		f, convErr := strconv.ParseFloat(arg.text, 64)
		if convErr != nil || f < 0 || f > 1 {
			return nil, p.errAt(arg, "probability must be between 0.0 and 1.0, found %q", arg.text)
		}
		// The wire format is a 32-bit threshold, not a float.
		return Rule{"type": "MATCH_RANDOM", "probability": int(f * 4294967295)}, nil

	case "tand", "tor", "txor", "tdiff", "tseq":
		idTok, err := p.argument(t, "tag id")
		if err != nil {
			return nil, err
		}
		id, err := p.number(idTok, 0, 0xffffffff, "tag id")
		if err != nil {
			return nil, err
		}
		valTok, err := p.argument(t, "tag value")
		if err != nil {
			return nil, err
		}
		val, err := p.number(valTok, 0, 0xffffffff, "tag value")
		if err != nil {
			return nil, err
		}
		types := map[string]string{
			"tand":  "MATCH_TAGS_BITWISE_AND",
			"tor":   "MATCH_TAGS_BITWISE_OR",
			"txor":  "MATCH_TAGS_BITWISE_XOR",
			"tdiff": "MATCH_TAGS_DIFFERENCE",
			"tseq":  "MATCH_TAG_SENDER",
		}
		return Rule{"type": types[name], "id": id, "value": val}, nil
	}
	return nil, p.errAt(t, "unknown match condition %q", t.text)
}

// ---- argument helpers --------------------------------------------

func (p *parser) namedOrNumber(t token, names map[string]int, min, max int, what string) (int, *Error) {
	if v, ok := names[strings.ToLower(t.text)]; ok {
		return v, nil
	}
	if _, err := strconv.ParseInt(strings.TrimPrefix(strings.ToLower(t.text), "0x"), 16, 64); err == nil && strings.HasPrefix(strings.ToLower(t.text), "0x") {
		v, _ := strconv.ParseInt(t.text[2:], 16, 64)
		if int(v) < min || int(v) > max {
			return 0, p.errAt(t, "%s %q is out of range %d-%d", what, t.text, min, max)
		}
		return int(v), nil
	}
	v, err := strconv.Atoi(t.text)
	if err != nil {
		return 0, p.errAt(t, "unknown %s %q", what, t.text)
	}
	if v < min || v > max {
		return 0, p.errAt(t, "%s %d is out of range %d-%d", what, v, min, max)
	}
	return v, nil
}

func (p *parser) number(t token, min, max int64, what string) (int, *Error) {
	text := strings.ToLower(t.text)
	base, digits := 10, text
	if strings.HasPrefix(text, "0x") {
		base, digits = 16, text[2:]
	}
	v, err := strconv.ParseInt(digits, base, 64)
	if err != nil {
		return 0, p.errAt(t, "%s must be a number, found %q", what, t.text)
	}
	if v < min || v > max {
		return 0, p.errAt(t, "%s %d is out of range %d-%d", what, v, min, max)
	}
	return int(v), nil
}

// portRange accepts "80" as well as "1000-2000"; a single value
// compiles to a range of one.
func (p *parser) portRange(t token) (int, int, *Error) {
	lo, hi, found := strings.Cut(t.text, "-")
	loV, err := p.number(token{lo, t.line, t.col}, 0, 0xffff, "port")
	if err != nil {
		return 0, 0, err
	}
	if !found {
		return loV, loV, nil
	}
	hiV, err := p.number(token{hi, t.line, t.col}, 0, 0xffff, "port")
	if err != nil {
		return 0, 0, err
	}
	if hiV < loV {
		return 0, 0, p.errAt(t, "port range %q ends before it starts", t.text)
	}
	return loV, hiV, nil
}

func (p *parser) ztAddress(t token) (string, *Error) {
	addr := strings.ToLower(t.text)
	if len(addr) != 10 {
		return "", p.errAt(t, "ZeroTier address %q must be exactly 10 hex digits", t.text)
	}
	if _, err := strconv.ParseUint(addr, 16, 64); err != nil {
		return "", p.errAt(t, "ZeroTier address %q must be hexadecimal", t.text)
	}
	return addr, nil
}

func (p *parser) macAddress(t token) (string, *Error) {
	parts := strings.Split(strings.ToLower(t.text), ":")
	if len(parts) != 6 {
		return "", p.errAt(t, "MAC address %q must have six colon-separated octets", t.text)
	}
	for _, part := range parts {
		if len(part) != 2 {
			return "", p.errAt(t, "MAC address %q must have two hex digits per octet", t.text)
		}
		if _, err := strconv.ParseUint(part, 16, 8); err != nil {
			return "", p.errAt(t, "MAC address %q is not hexadecimal", t.text)
		}
	}
	return strings.Join(parts, ":"), nil
}

// ---- decompiler --------------------------------------------------

var (
	etherTypeNames  = invert(etherTypes)
	ipProtocolNames = invert(ipProtocols)
)

func invert(m map[string]int) map[int]string {
	out := make(map[int]string, len(m))
	for k, v := range m {
		// Several names can share a value (icmpv6/icmp6); keep the
		// first alphabetically so output is stable.
		if existing, ok := out[v]; !ok || k < existing {
			out[v] = k
		}
	}
	return out
}

// Decompile renders a compiled rule array as a readable script. It is
// the fallback for networks whose source text was never stored -- for
// instance every network migrated from another controller -- so that
// the editor has something to show besides raw JSON.
func Decompile(rules []Rule) string {
	var b strings.Builder
	var pending []string

	for _, r := range rules {
		typ, _ := r["type"].(string)
		if strings.HasPrefix(typ, "ACTION_") {
			b.WriteString(actionText(typ, r))
			for _, m := range pending {
				b.WriteString("\n\t")
				b.WriteString(m)
			}
			b.WriteString("\n;\n")
			pending = nil
			continue
		}

		text := matchText(typ, r)
		if truthy(r["not"]) {
			text = "not " + text
		}
		if len(pending) > 0 {
			if truthy(r["or"]) {
				text = "or " + text
			} else {
				text = "and " + text
			}
		}
		pending = append(pending, text)
	}

	// Matches with no terminating action can never fire; surface them
	// rather than dropping them silently on a round-trip.
	if len(pending) > 0 {
		b.WriteString("# WARNING: match conditions with no action\n")
		for _, m := range pending {
			b.WriteString("# " + m + "\n")
		}
	}
	return b.String()
}

func actionText(typ string, r Rule) string {
	switch typ {
	case "ACTION_ACCEPT":
		return "accept"
	case "ACTION_DROP":
		return "drop"
	case "ACTION_BREAK":
		return "break"
	case "ACTION_TEE":
		return fmt.Sprintf("tee %d %s", intOf(r["length"]), stringOf(r["address"]))
	case "ACTION_WATCH":
		return fmt.Sprintf("watch %d %s", intOf(r["length"]), stringOf(r["address"]))
	case "ACTION_REDIRECT":
		return fmt.Sprintf("redirect %s", stringOf(r["address"]))
	}
	return "# unknown action " + typ
}

func matchText(typ string, r Rule) string {
	switch typ {
	case "MATCH_ETHERTYPE":
		v := intOf(r["etherType"])
		if name, ok := etherTypeNames[v]; ok {
			return "ethertype " + name
		}
		return fmt.Sprintf("ethertype %d", v)
	case "MATCH_IP_PROTOCOL":
		v := intOf(r["ipProtocol"])
		if name, ok := ipProtocolNames[v]; ok {
			return "ipprotocol " + name
		}
		return fmt.Sprintf("ipprotocol %d", v)
	case "MATCH_IPV4_SOURCE", "MATCH_IPV6_SOURCE":
		return "ipsrc " + stringOf(r["ip"])
	case "MATCH_IPV4_DEST", "MATCH_IPV6_DEST":
		return "ipdest " + stringOf(r["ip"])
	case "MATCH_IP_SOURCE_PORT_RANGE":
		return "sport " + rangeText(r)
	case "MATCH_IP_DEST_PORT_RANGE":
		return "dport " + rangeText(r)
	case "MATCH_CHARACTERISTICS":
		return "chr " + characteristicNames(stringOf(r["mask"]))
	case "MATCH_SOURCE_ZEROTIER_ADDRESS":
		return "ztsrc " + stringOf(r["zt"])
	case "MATCH_DEST_ZEROTIER_ADDRESS":
		return "ztdest " + stringOf(r["zt"])
	case "MATCH_MAC_SOURCE":
		return "macsrc " + stringOf(r["mac"])
	case "MATCH_MAC_DEST":
		return "macdest " + stringOf(r["mac"])
	case "MATCH_ICMP":
		return fmt.Sprintf("icmp %d %d", intOf(r["icmpType"]), intOf(r["icmpCode"]))
	case "MATCH_IP_TOS":
		return fmt.Sprintf("iptos %d %s", intOf(r["mask"]), rangeText(r))
	case "MATCH_RANDOM":
		return fmt.Sprintf("random %.4f", float64(intOf(r["probability"]))/4294967295.0)
	case "MATCH_TAGS_BITWISE_AND":
		return fmt.Sprintf("tand %d %d", intOf(r["id"]), intOf(r["value"]))
	case "MATCH_TAGS_BITWISE_OR":
		return fmt.Sprintf("tor %d %d", intOf(r["id"]), intOf(r["value"]))
	case "MATCH_TAGS_BITWISE_XOR":
		return fmt.Sprintf("txor %d %d", intOf(r["id"]), intOf(r["value"]))
	case "MATCH_TAGS_DIFFERENCE":
		return fmt.Sprintf("tdiff %d %d", intOf(r["id"]), intOf(r["value"]))
	case "MATCH_TAG_SENDER":
		return fmt.Sprintf("tseq %d %d", intOf(r["id"]), intOf(r["value"]))
	}
	return "# unknown match " + typ
}

func rangeText(r Rule) string {
	start, end := intOf(r["start"]), intOf(r["end"])
	if start == end {
		return strconv.Itoa(start)
	}
	return fmt.Sprintf("%d-%d", start, end)
}

func characteristicNames(mask string) string {
	v, err := strconv.ParseUint(mask, 16, 64)
	if err != nil {
		return mask
	}
	var names []string
	for name, bit := range characteristics {
		if v&bit != 0 {
			names = append(names, name)
		}
	}
	if len(names) == 0 {
		return mask
	}
	sort.Strings(names)
	return strings.Join(names, ",")
}

// ---- JSON-shaped value helpers -----------------------------------
//
// Rules arrive either from the controller (numbers decoded as
// float64) or from Compile (plain int), so both have to be accepted.

func intOf(v any) int {
	switch n := v.(type) {
	case int:
		return n
	case int64:
		return int(n)
	case float64:
		return int(n)
	case string:
		i, _ := strconv.Atoi(n)
		return i
	}
	return 0
}

func stringOf(v any) string {
	s, _ := v.(string)
	return s
}

func truthy(v any) bool {
	b, _ := v.(bool)
	return b
}
