package lab

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"warren/core/routing"
	"warren/core/state"
)

func splitFixture(t *testing.T, examples string) string {
	t.Helper()
	dir := t.TempDir()
	if err := os.Chmod(dir, 0700); err != nil {
		t.Fatal(err)
	}
	for _, part := range []string{"lists", "credentials"} {
		if err := os.Mkdir(filepath.Join(dir, part), 0700); err != nil {
			t.Fatal(err)
		}
	}
	names := []string{"binding.json", "routing.json", "lists/blocked.txt", "lists/direct.txt", "lists/proxy.txt", "lists/proxy-ip.txt"}
	if filepath.Base(examples) == "home" {
		names = append(names, "lists/personal-ai.txt", "lists/aitools.txt")
	}
	for _, f := range names {
		b, err := os.ReadFile(filepath.Join(examples, f))
		if err != nil {
			t.Fatal(err)
		}
		if err = os.WriteFile(filepath.Join(dir, f), b, 0600); err != nil {
			t.Fatal(err)
		}
	}
	short := "0123456789abcdef"
	cred := routing.Credential{SchemaVersion: 1, UUID: "deadc0de-1234-4234-8234-123456789abc", ServerName: "origin.example.test", PublicKey: strings.Repeat("A", 43), ShortID: &short, Fingerprint: "chrome", Flow: "xtls-rprx-vision", PacketEncoding: "xudp"}
	if err := os.WriteFile(filepath.Join(dir, "credentials/lab-main.json"), pretty(cred), 0600); err != nil {
		t.Fatal(err)
	}
	if filepath.Base(examples) == "home" {
		if err := os.WriteFile(filepath.Join(dir, "credentials/lab-ai.json"), pretty(cred), 0600); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

func TestCleanSplitPlan(t *testing.T) {
	dir := splitFixture(t, "../../docs/warren-next/examples/split")
	s, err := LoadSplit(dir)
	if err != nil {
		t.Fatal(err)
	}
	yaml := string(s.files["mihomo.yaml"])
	for _, part := range []string{"192.0.2.1:1053", `"store-fake-ip": true`, "MATCH,DIRECT", "lst-proxy-ip"} {
		if !strings.Contains(yaml, part) {
			t.Fatal("missing", part)
		}
	}
	summary := string(pretty(s.Summary()))
	for _, secret := range []string{"deadc0de", "0123456789abcdef", "origin.example.test", s.binding.WANMAC, s.binding.ExpectedIPv4} {
		if strings.Contains(summary, secret) {
			t.Fatal("private data in plan")
		}
	}
	p, err := routing.Load(s.plan.Model, filepath.Join(dir, "lists"))
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct{ domain, ip, want string }{
		{"blocked.example.test", "198.51.100.20", "blocked"},
		{"bank.example.test", "198.51.100.20", "direct"},
		{"www.common.example.test", "203.0.113.99", "proxy"},
		{"other.example.test", "198.51.100.20", "proxy-ip"},
		{"other.example.test", "203.0.113.99", "final"},
	} {
		got, err := p.Explain(routing.Query{Source: "192.0.2.42", Domain: tc.domain, Destination: tc.ip})
		if err != nil || got.RuleID != tc.want {
			t.Fatal(tc, got, err)
		}
	}
	d, err := p.Explain(routing.Query{Source: "192.0.2.43", Domain: "common.example.test"})
	if err != nil || d.State != "unmanaged" {
		t.Fatal(d, err)
	}
}

func TestSplitRejectsIncompatibleProfile(t *testing.T) {
	for _, tc := range []struct{ file, from, to string }{
		{"binding.json", "192.0.2.42/32", "192.0.2.0/24"},
		{"binding.json", "general", "other"},
		{"routing.json", "203.0.113.25", "host.example.test"},
		{"routing.json", "192.0.2.53", "192.0.2.1"},
		{"routing.json", "203.0.113.25", "192.0.2.1"},
		{"routing.json", "normal", "priority"},
		{"lists/proxy-ip.txt", "198.51.100.0/24", "# empty"},
	} {
		dir := splitFixture(t, "../../docs/warren-next/examples/split")
		path := filepath.Join(dir, tc.file)
		b, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		if err = os.WriteFile(path, bytes.ReplaceAll(b, []byte(tc.from), []byte(tc.to)), 0600); err != nil {
			t.Fatal(err)
		}
		if _, err = LoadSplit(dir); err == nil {
			t.Fatal("accepted", tc)
		}
	}
}

type rejectCapture struct{ Runner }

func (r rejectCapture) Run(ctx context.Context, args []string, b []byte) ([]byte, error) {
	if strings.Join(args, " ") == "nft -c -f -" && bytes.Contains(b, []byte("tproxy ip")) {
		return nil, errors.New("missing module")
	}
	return r.Runner.Run(ctx, args, b)
}

func TestMissingCapturePrerequisitesDoNotChangeJournal(t *testing.T) {
	for _, active := range []bool{false, true} {
		for _, noFirewall := range []bool{false, true} {
			store, in, p, r := persistentFixture(t)
			c := state.NewCoordinator(store, admittedFake{p})
			if active {
				if _, err := store.Stage(in); err != nil {
					t.Fatal(err)
				}
				if err := c.Apply(1); err != nil {
					t.Fatal(err)
				}
				in.ExpectedRevision = 1
			}
			g, err := store.Stage(in)
			if err != nil {
				t.Fatal(err)
			}
			before, err := os.ReadFile(filepath.Join(p.root, "state.json"))
			if err != nil {
				t.Fatal(err)
			}
			oldEngine := r.engine
			if noFirewall {
				r.firewallDown = true
			} else {
				p.c.runner = rejectCapture{r}
			}
			if err = c.Apply(g.Revision); err == nil || routing.ExitCode(err) != 4 {
				t.Fatal("unsafe apply", err)
			}
			after, err := os.ReadFile(filepath.Join(p.root, "state.json"))
			if err != nil || !bytes.Equal(before, after) || r.engine != oldEngine || r.capture != active || r.table != active || r.route != active || r.rule != active {
				t.Fatal("preflight changed journal or active path")
			}
		}
	}
}
