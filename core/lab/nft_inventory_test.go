package lab

import (
	"bytes"
	"encoding/json"
	"os"
	"strings"
	"testing"
	"time"
)

func TestInventoryFromOpenWrt(t *testing.T) {
	data, e := os.ReadFile("testdata/nft-1.1.6.json")
	if e != nil {
		t.Fatal(e)
	}
	s := Spec{Mode: "isolated-w3-runtime", Token: strings.Repeat("1", 32), LANIP: "192.0.2.1", LANPrefix: "192.0.2.0/24", Sources: []string{"192.0.2.8/32"}, Interfaces: []string{"br-lan"}}
	if g, c, e := inspectRules(data, s); e != nil || !g || !c {
		t.Fatal(g, c, e)
	}
	for _, tc := range []struct {
		before, after string
		guard         bool
	}{
		{`"drop": null`, `"accept": null`, false}, {`"ipv6"`, `"ipv4"`, false}, {`"192.0.2.8"`, `"192.0.2.9"`, false},
		{`"prio": -10,`, `"prio": 50,`, false}, {`"port": 1053`, `"port": 53`, true}, {`"port": 1536`, `"port": 80`, true}, {"1073741824", "4", true},
	} {
		b := bytes.ReplaceAll(data, []byte(tc.before), []byte(tc.after))
		g, c, e := inspectRules(b, s)
		if e != nil || c || g != tc.guard {
			t.Errorf("%s: %v %v %v", tc.before, g, c, e)
		}
	}
	var ranges []any
	if e = json.Unmarshal([]byte(`[{"range":["192.0.2.8","192.0.2.9"]},{"prefix":{"addr":"192.0.2.10","len":31}}]`), &ranges); e != nil {
		t.Fatal(e)
	}
	a := sourceSpans(ranges)
	b := sourceSpans([]any{"192.0.2.8/30"})
	if len(a) != 1 || a[0] != b[0] {
		t.Fatal(a, b)
	}
}
func TestSupervisorMissingRulesAndSecondOfflineLoss(t *testing.T) {
	s, p, r, g := bootFixture(t)
	if e := p.EnableBoot(s, 1); e != nil {
		t.Fatal(e)
	}
	r.capture = true
	ss, _ := s.Status()
	for _, chain := range []string{"dns", "capture", "guard"} {
		r.drift = "missing-" + chain
		if v, e := p.observe(ss.Record); e != nil || v.Healthy || v.Capture || v.Guard != (chain != "guard") {
			t.Fatal(chain, v, e)
		}
	}
	if e := p.Hold(); e == nil {
		t.Fatal("accepted partial hold")
	}
	r.drift = ""
	r.wan = false
	loop := supervisorState{initialized: true, generation: g.ID, pid: 12345}
	for i := range 2 {
		r.table = false
		if e := p.superviseStep(s, &loop, time.Unix(int64(200+i), 0)); e != nil || !r.table || r.capture {
			t.Fatal(i, e)
		}
	}
}
