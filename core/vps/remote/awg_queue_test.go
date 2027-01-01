package remote

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestQueueActions(t *testing.T) {
	for _, op := range []string{"awg-queues-on", "awg-queues-off"} {
		a := Action{Op: op, Sequence: 1}
		if !a.valid() {
			t.Fatal(op)
		}
		a.Profile = "priority"
		if a.valid() {
			t.Fatal("unexpected profile")
		}
		a.Profile = ""
		a.Client = "other"
		if a.valid() {
			t.Fatal("unexpected client")
		}
	}
}
func TestQueueRateHandoff(t *testing.T) {
	p := []peer{{"phone", "172.27.86.2/32", "limit_10mbit"}, {"idle", "172.27.86.3/32", "standard"}}
	live := map[string]string{"prerouting": `iifname "awg0" ip saddr 172.27.86.2 limit rate over 1250000 bytes/second drop comment "warren_phone_limit_10mbit_saddr" # handle 7`,
		"postrouting": `oifname "awg0" ip daddr 172.27.86.2 limit rate over 1250000 bytes/second drop comment "warren_phone_limit_10mbit_daddr" # handle 8`}
	b, e := queueSwitch(p, live, true)
	if e != nil || strings.Count(b, "counter comment") != 2 || strings.Contains(b, "drop") || !strings.Contains(b, "postrouting handle 8") {
		t.Fatal(e, b)
	}
	orig := live["prerouting"]
	for _, wrong := range []string{"", orig + "\n" + orig, strings.Replace(orig, "1250000", "100", 1), strings.Replace(orig, "awg0", "eth0", 1), strings.Replace(orig, "# handle 7", "# handle 0", 1)} {
		live["prerouting"] = wrong
		if b, e := queueSwitch(p, live, true); e == nil || b != "" {
			t.Fatal("unsafe replacement", b)
		}
	}
	live["prerouting"] = orig
	for k, v := range live {
		live[k] = strings.Replace(v, "limit rate over 1250000 bytes/second drop", "counter packets 760 bytes 893213", 1)
	}
	if b, e = queueSwitch(p, live, true); b != "" || e != nil {
		t.Fatal("not idempotent", b, e)
	}
	if b, e = queueSwitch(p, live, false); e != nil || strings.Count(b, "1250000 bytes/second drop") != 2 {
		t.Fatal("rollback", b, e)
	}
}
func TestQueuePlanIndependent(t *testing.T) {
	l := queueLinks[1]
	v := newQueueView()
	v.root = true
	v.ingress = true
	for _, i := range []int{2, 3, 4} {
		v.classes[i] = 1250000
		v.leaves[i] = true
		v.filters[i] = true
		v.redirect[i] = true
	}
	if !v.complete(l, v.classes) || v.plan(l, v.classes) != "" {
		t.Fatal("healthy classes must not be touched")
	}
	b := v.plan(l, queueRates{2: 1250000, 3: 125000, 254: 1250000})
	for _, s := range []string{"classid 342:3 htb rate 1000000bit", "target 12ms", "class del dev awg0 classid 342:4", "172.27.86.254/32 flowid 342:fe", "action mirred egress redirect dev wrn-awg-ifb"} {
		if !strings.Contains(b, s) {
			t.Fatal(s, b)
		}
	}
	if strings.Contains(b, "342:2") || strings.Contains(b, "pref 2\n") || strings.Contains(b, "root handle") {
		t.Fatal(b)
	}
	if strings.Index(b, "parent ffff: protocol ip pref 4") > strings.Index(b, "class del") {
		t.Fatal(b)
	}
	v.redirect[2] = false
	if v.complete(l, v.classes) || !strings.Contains(v.plan(l, v.classes), "pref 2 u32 match ip src") {
		t.Fatal("lost redirect")
	}
}
func TestQueueReadback(t *testing.T) {
	var fs []tcEntry
	if json.Unmarshal([]byte(`[{"protocol":"ip","pref":2,"kind":"u32","options":{"flowid":"342:2","match":{"value":"ac1b5602","mask":"ffffffff","off":16}}}]`), &fs) != nil {
		t.Fatal()
	}
	if newQueueView().parseFilters(queueLinks[1], fs, false) != nil {
		t.Fatal("valid filter rejected")
	}
	fs[0].Options.Match.Off = 12
	if newQueueView().parseFilters(queueLinks[1], fs, false) == nil {
		t.Fatal("wrong direction")
	}
	fs[0].Options.Match.Value = "ac1b5603"
	if newQueueView().parseFilters(queueLinks[0], fs, false) == nil {
		t.Fatal("foreign filter")
	}
}

func TestQueueTrafficDoesNotInvalidateHTB(t *testing.T) {
	l := queueLinks[0]
	// An unscoped dump also returns ephemeral fq_codel flows (e.g. 3502:bd).
	list := func(kind, dev string, args ...string) ([]tcEntry, error) {
		if dev != queueIFB {
			t.Fatal(dev)
		}
		var raw string
		switch kind {
		case "qdisc":
			raw = `[{"kind":"htb","handle":"341:","root":true},{"kind":"fq_codel","handle":"3502:","parent":"341:2","options":{"limit":128,"target":4999,"interval":99999}}]`
		case "class":
			raw = `[{"class":"htb","handle":"341:2","root":true,"rate":1250000,"ceil":1250000}]`
			if strings.Join(args, " ") != "parent 341:" {
				raw = raw[:len(raw)-1] + `,{"class":"fq_codel","handle":"3502:bd","parent":"3502:"}]`
			}
		case "filter":
			raw = `[{"kind":"u32","protocol":"ip","pref":2,"options":{"flowid":"341:2","match":{"value":"ac1b5602","mask":"ffffffff","off":12}}}]`
		default:
			t.Fatal(kind)
		}
		var out []tcEntry
		e := json.Unmarshal([]byte(raw), &out)
		return out, e
	}
	v, e := inspectTC(l, list)
	if e != nil || !v.complete(l, queueRates{2: 1250000}) {
		t.Fatal(v, e)
	}
}
