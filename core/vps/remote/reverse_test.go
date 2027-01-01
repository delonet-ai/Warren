package remote

import (
	"encoding/json"
	"strings"
	"testing"
)

func hotFixture(t *testing.T) hopPlan {
	t.Helper()
	p := hopFixture(t)
	var e error
	p.Reverse = &hopRole{}
	if p.Reverse.Client, e = newCredential(); e != nil {
		t.Fatal(e)
	}
	if p.Reverse.Link, e = newCredential(); e != nil {
		t.Fatal(e)
	}
	p.Assignment = p.assignment()
	return p
}

func TestReversePairDirectionAndIsolation(t *testing.T) {
	p := hotFixture(t)
	m := p.config(true, p.EntryIP, p.ExitIP)
	e := p.config(false, p.ExitIP, p.ExitIP)
	var entry, exit struct {
		In []struct {
			Tag, Listen string
			Port        int
		} `json:"inbounds"`
		Out []struct {
			Tag, Protocol string
			Settings      struct {
				Address string
				Port    int
				Reverse struct{ Tag string }
			}
		} `json:"outbounds"`
		Routing struct {
			Rules []struct {
				InboundTag, Source []string
				OutboundTag        string
			}
		}
	}
	if json.Unmarshal(m, &entry) != nil || json.Unmarshal(e, &exit) != nil {
		t.Fatal("invalid config")
	}
	for _, o := range entry.Out {
		if o.Protocol == "freedom" || o.Tag == "register" {
			t.Fatal("unrestricted M or wrong initiator")
		}
	}
	for _, i := range exit.In {
		if i.Port == p.Port+4 || i.Port == p.Port+3 {
			t.Fatal("reverse listener on E")
		}
	}
	if len(entry.In) != 5 || len(exit.In) != 3 || entry.In[2].Port != p.Port+3 || entry.In[3].Port != p.Port+4 || entry.In[3].Tag != "registration" {
		t.Fatal("wrong listener scope")
	}
	reg := exit.Out[len(exit.Out)-1]
	if reg.Tag != "register" || reg.Settings.Reverse.Tag != "registered-general" || reg.Settings.Address != p.EntryIP || reg.Settings.Port != p.Port+4 {
		t.Fatal("incorrect reverse registration")
	}
	if exit.Routing.Rules[0].OutboundTag != "deny" || exit.Routing.Rules[len(exit.Routing.Rules)-1].OutboundTag != "to-general" {
		t.Fatal("unguarded E")
	}
	for _, r := range entry.Routing.Rules {
		if r.InboundTag[0] == "reverse-general" && (r.OutboundTag != "reverse-link" || r.Source[0] != p.Source+"/32") {
			t.Fatal("wrong portal binding")
		}
	}
	routes := p.routes()
	if routes.Hop == routes.Reverse || routes.Exit != p.ExitIP || !strings.Contains(routes.ReturnLink, p.Reverse.Client.UUID) || strings.Contains(routes.ReturnLink, p.Reverse.Link.UUID) {
		t.Fatal("wrong credential sharing")
	}
	if strings.Contains(string(e), p.Reverse.Client.Private) || strings.Contains(string(e), p.Reverse.Link.Private) || strings.Contains(string(e), p.Reverse.Client.UUID) {
		t.Fatal("credentials crossed scope")
	}
	p.Reverse = nil
	if p.Assignment == p.assignment() || p.routes().Reverse != "" || strings.Contains(string(p.config(true, p.EntryIP, p.ExitIP)), "reverse-link") {
		t.Fatal("silent mode change")
	}
}
func TestReverseSocketPair(t *testing.T) {
	const n = 38440
	m := hopObservation{State: "running", Ports: []int{n + 3}, ReverseLinks: []int{46721, 46722}}
	e := hopObservation{State: "running", ReverseLinks: []int{46722}}
	if reverseProof(n, true, false, m, e) != nil || reverseProof(n, false, true, m, e) == nil {
		t.Fatal("role confusion")
	}
	e.ReverseLinks = []int{54233}
	if reverseProof(n, true, true, m, e) == nil {
		t.Fatal("unrelated sockets")
	}
	e.ReverseLinks = []int{46721}
	m.Ports = []int{n, n + 3}
	e.Ports = []int{n}
	if reverseProof(n, true, false, m, e) == nil || reverseProof(n, true, true, m, e) != nil || reverseProof(n, false, true, m, e) != nil {
		t.Fatal("isolated vs live probes")
	}
	m.Ports = append(m.Ports, n+1)
	if reverseProof(n, true, true, m, e) == nil {
		t.Fatal("unexpected control path")
	}
	m.Ports = []int{n}
	e.ReverseLinks = nil
	if reverseProof(n, false, true, m, e) != nil || reverseProof(n, true, true, m, e) == nil {
		t.Fatal("reverse outage should leave Hop usable")
	}
}

func TestProbeIgnoresOnlyExpectedResidualEgressSockets(t *testing.T) {
	const base = 38540
	m := hopObservation{State: "running", Ports: []int{base + 3}, ReverseLinks: []int{51001}}
	e := hopObservation{State: "running", Ports: []int{base, base + 1}, ReverseLinks: []int{51001}}
	if reverseProof(base, true, false, m, e) != nil {
		t.Fatal("idle UDP from previous probe")
	}
	e.Ports = append(e.Ports, base+3)
	if reverseProof(base, true, false, m, e) == nil {
		t.Fatal("unexpected listener on exit")
	}
	e.Ports = []int{base + 1}
	m.Ports = []int{base}
	if reverseProof(base, false, false, m, e) == nil {
		t.Fatal("control connection used as Hop evidence")
	}
	e.Ports = append(e.Ports, base)
	if reverseProof(base, false, false, m, e) != nil {
		t.Fatal("legitimate Hop with idle control association")
	}
}
