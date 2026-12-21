package lab

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"warren/core/routing"
)

func TestTransitNeverSelected(t *testing.T) {
	dir := splitFixture(t, "../../docs/warren-next/examples/home")
	path := filepath.Join(dir, "routing.json")
	m, err := routing.ReadModel(path)
	if err != nil {
		t.Fatal(err)
	}
	hop := routing.Endpoint{ID: "relay", Owner: "user", Type: "vless-reality", Server: "203.0.113.80", Port: 443, CredentialRef: "lab-main", TransitOnly: true}
	m.Endpoints = append(m.Endpoints, hop)
	for i, e := range m.Endpoints {
		if e.ID == "exit-main" {
			m.Endpoints[i].Via = "relay"
		}
	}
	if err = os.WriteFile(path, pretty(m), 0600); err != nil {
		t.Fatal(err)
	}
	s, err := LoadSplit(dir)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Count(string(s.files["mihomo.yaml"]), `"dialer-proxy": "ep-relay"`) != 1 || len(s.Summary()["exits"].([]string)) != 2 {
		t.Fatal("unexpected role")
	}
	for _, change := range []func(*routing.Model){
		func(m *routing.Model) { m.Groups[0].Members = append(m.Groups[0].Members, "relay") },
		func(m *routing.Model) { m.Endpoints[2].Via = "relay" },
		func(m *routing.Model) { m.Endpoints[2].TransitOnly = false },
		func(m *routing.Model) { m.Endpoints[2].ID = "absent" },
		func(m *routing.Model) { m.Endpoints[2].Server = "203.0.113.25" },
		func(m *routing.Model) { m.Endpoints[2].Server = "203.0.113.26" },
		func(m *routing.Model) {
			for i := range m.Endpoints {
				m.Endpoints[i].Via = ""
			}
		},
	} {
		// Preserve the append order used by this fixture.
		copyM := m
		copyM.Endpoints = append([]routing.Endpoint(nil), m.Endpoints...)
		copyM.Groups = append([]routing.Group(nil), m.Groups...)
		change(&copyM)
		if err = os.WriteFile(path, pretty(copyM), 0600); err != nil {
			t.Fatal(err)
		}
		if _, err = LoadSplit(dir); err == nil {
			t.Fatal("invalid transit accepted")
		}
	}
}
