package routing

import (
	"bytes"
	"fmt"
	"slices"
)

// AWG modes select a loopback listener, never an outbound proxy directly.
// All explicit rules (including REJECT, exclusions and group gates) still win.
const (
	AWGSplitPort   = 16531
	AWGGeneralPort = 16532
	AWGListedPort  = 16533
	AWGPrivate     = "0.0.0.0/8,10.0.0.0/8,100.64.0.0/10,127.0.0.0/8,169.254.0.0/16,172.16.0.0/12,192.168.0.0/16,224.0.0.0/3"
)

func awgListeners() []any {
	var out []any
	for i, name := range []string{"split", "general", "listed"} {
		out = append(out, object("name", "awg-"+name, "type", "tproxy", "listen", "127.0.0.1", "port", []int{AWGSplitPort, AWGGeneralPort, AWGListedPort}[i], "udp", true))
	}
	return out
}

// Runtime-only extension of Warren's canonical YAML. Never rewrite a signed
// generation or accept arbitrary YAML. Fail closed if the emitter changes.
func WithAWGRules(config []byte, general, priority string, extra []string) ([]byte, error) {
	target := groupName(general)
	if slices.Contains(extra, general) || general == priority {
		target = GateName(general, priority)
	}
	const start = "\n\"rules\":\n"
	const end = "  - \"MATCH,DIRECT\"\n"
	before, rules, ok := bytes.Cut(config, []byte(start))
	last, after, found := bytes.Cut(rules, []byte(end))
	if !ok || !found || bytes.Contains(after, []byte(end)) || !idPattern.MatchString(general) {
		return nil, invalid("awg", "неизвестный формат правил")
	}
	// FakeIP can resolve to an internal address. Guard only these inbounds,
	// after explicit corporate denies and before the first possible DIRECT.
	guard := "  - \"AND,((OR,((IN-NAME,awg-split),(IN-NAME,awg-general),(IN-NAME,awg-listed))),(" + privateMatcher() + ")),REJECT\"\n"
	var out bytes.Buffer
	out.Write(before)
	out.WriteString(start)
	for _, line := range bytes.SplitAfter(last, []byte("\n")) {
		if bytes.HasSuffix(line, []byte(",DIRECT\"\n")) && !bytes.Contains(line, []byte("SRC-IP-CIDR,")) {
			out.WriteString(guard)
			guard = ""
		}
		out.Write(line)
	}
	out.WriteString(guard)
	fmt.Fprintf(&out, "  - \"IN-NAME,awg-general,%s\"\n  - \"IN-NAME,awg-listed,REJECT\"\n", target)
	out.WriteString(end)
	out.Write(after)
	return out.Bytes(), nil
}
