package routing

import (
	"bytes"
	"strings"
	"testing"
)

func TestAWGRuntime(t *testing.T) {
	cfg := []byte("header\n\"rules\":\n  - \"RULE-SET,corp,REJECT\"\n  - \"RULE-SET,home,DIRECT\"\n  - \"RULE-SET,ai,warren-priority\"\n  - \"MATCH,DIRECT\"\nend")
	for _, extra := range [][]string{nil, {"general"}} {
		src := bytes.Clone(cfg)
		got, e := WithAWGRules(src, "general", "ai", extra)
		if e != nil || !bytes.Equal(src, cfg) {
			t.Fatal("generation mutated", e)
		}
		target := "grp-general"
		if extra != nil {
			target = GateName("general", "ai")
		}
		tail := string(got)
		for _, s := range []string{"corp,REJECT", "IP-CIDR,192.168.0.0/16", "home,DIRECT", "ai,warren-priority", "IN-NAME,awg-general," + target, "IN-NAME,awg-listed,REJECT", "MATCH,DIRECT", "end"} {
			var ok bool
			_, tail, ok = strings.Cut(tail, s)
			if !ok {
				t.Fatal("lost rule or precedence:", s)
			}
		}
	}
	if _, e := WithAWGRules(bytes.ReplaceAll(cfg, []byte("MATCH"), []byte("UNKNOWN")), "general", "ai", nil); e == nil {
		t.Fatal("unsafe fallback")
	}
	listeners := string(AWGListeners("general", "ai", nil))
	if strings.Count(listeners, "\"type\": \"tproxy\"") != 3 || strings.Count(listeners, "\"udp\": true") != 3 || strings.Contains(listeners, "0.0.0.0") || bytes.Contains(ManagedListeners("general", "ai", nil), []byte("awg-")) {
		t.Fatal("AWG listener scope")
	}
}
