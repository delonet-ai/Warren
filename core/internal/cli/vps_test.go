package cli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestVPSOfflineCLI(t *testing.T) {
	const base = "../../../docs/warren-next/examples/vps/"
	opts := []string{"--config", base + "routing.json", "--inventory", base + "inventory.json"}
	run := func(op string, opts []string) map[string]any {
		t.Helper()
		code, r, raw := invoke(t, append([]string{"vps", op}, opts...)...)
		if code != 0 || r["scope"] != "vps" || r["active_generation"] != nil || r["operation_id"] != nil {
			t.Fatal(code, r)
		}
		for _, private := range []string{"lab-general-", "192.0.2.10", "SHA256:", "observed_key"} {
			if strings.Contains(raw, private) {
				t.Fatal("disclosed private data")
			}
		}
		return r["data"].(map[string]any)
	}
	p := run("plan", opts)
	if p["ready_to_apply"] != false || len(p["steps"].([]any)) != 4 {
		t.Fatal(p)
	}
	for _, fault := range []string{"before-write", "after-write", "foreign-owner"} {
		data := run("simulate", append(opts, "--fault", fault, "--step", "2"))
		if data["plan"].(map[string]any)["digest"] != p["digest"] {
			t.Fatal("plan changed")
		}
		if fault == "foreign-owner" {
			if data["state"] != "needs_reconcile" || data["simulated_writes"] != float64(2) {
				t.Fatal(data)
			}
		} else if data["simulated_writes"] != float64(4) || data["state"] != "simulated_prepared" {
			t.Fatal(data)
		}
	}
	for _, args := range [][]string{{"apply"}, {"plan"}, {"simulate", "--step", "1"}, {"simulate", "--fault", "after-write", "--step", "0"}, {"simulate", "--fault", "after-write", "--step", "5"}, {"plan", "--fault", "foreign-owner"}, {"simulate", "--fault", "unknown", "--step", "2"}} {
		cmd := append([]string{"vps"}, args...)
		if len(args) > 1 {
			cmd = append(cmd, opts...)
		}
		code, r, _ := invoke(t, cmd...)
		if code != 2 || r["scope"] != "vps" || r["data"] != nil {
			t.Fatal(args, code, r)
		}
	}
	bad := filepath.Join(t.TempDir(), "bad.json")
	original, err := os.ReadFile(base + "inventory.json")
	if err != nil {
		t.Fatal(err)
	}
	for _, insertion := range []string{`"private_key":"never-print-this",`, `"Revision":2,`, `"revision":2,`, `"no\u0064es":[],`, `"nodes":null,`} {
		if err = os.WriteFile(bad, []byte("{"+insertion+string(original[1:])), 0600); err != nil {
			t.Fatal(err)
		}
		code, _, raw := invoke(t, "vps", "plan", "--inventory", bad, "--config", base+"routing.json")
		if code != 2 || strings.Contains(raw, "never-print-this") || strings.Contains(raw, bad) {
			t.Fatal("strict decode or redaction failed")
		}
	}
}

func TestVPSRemoteRejectsAmbiguousCommands(t *testing.T) {
	for _, args := range [][]string{
		{"apply", "--home", "/private"}, {"prepare", "--home", "/private", "--port", "22"},
		{"inspect", "--home", "/private", "--command", "never-print-this"},
		{"backup", "--home", "/private", "--port", "1234"},
		{"rollback", "--home", "/private", "--id", "id", "--port", "5000"},
		{"status", "--id", "id"}, {"resume", "--home", "/private", "--inventory", "never-print-this"},
	} {
		code, r, raw := invoke(t, append([]string{"vps"}, args...)...)
		if code != 2 || r["scope"] != "vps" || r["data"] != nil || strings.Contains(raw, "never-print-this") {
			t.Fatal(args, code)
		}
	}
}

func TestHopRequiresExplicitScopeAndID(t *testing.T) {
	for _, args := range [][]string{
		{"prepare", "--home", "/private", "--port", "65534"},
		{"activate", "--home", "/private", "--id", "abc", "--group", "aitools"},
		{"remove", "--home", "/private"},
		{"publish", "--id", "abc", "--persistent"},
		{"rollback", "--home", "/private", "--id", "abc", "--port", "5000"},
		{"verify", "--command", "never-print-this"},
	} {
		code, r, raw := invoke(t, append([]string{"hop"}, args...)...)
		if code != 2 || r["scope"] != "hop" || r["data"] != nil || strings.Contains(raw, "never-print-this") {
			t.Fatal(args, code)
		}
	}
}

func TestReverseIsExplicitAndBounded(t *testing.T) {
	for _, args := range [][]string{
		{"prepare", "--home", "/private", "--port", "65532", "--reverse"},
		{"activate", "--home", "/private", "--id", "abc", "--reverse"},
		{"check", "--home", "/private", "--id", "abc", "--reverse"},
		{"prepare", "--home", "/private", "--port", "39000", "--reverse", "--group", "aitools"},
	} {
		code, r, _ := invoke(t, append([]string{"hop"}, args...)...)
		if code != 2 || r["scope"] != "hop" || r["data"] != nil {
			t.Fatal(args, code)
		}
	}
}

func TestHopMaintenanceExplicitAndScoped(t *testing.T) {
	for _, cmd := range []string{"health", "pause", "resume", "recover"} {
		for _, args := range [][]string{
			{"--home", "/private"},
			{"--home", "/private", "--id", "abc", "--group", "aitools"},
			{"--home", "/private", "--id", "abc", "--persistent"},
			{"--home", "/private", "--id", "abc", "--command", "must-not-run"},
		} {
			code, r, raw := invoke(t, append([]string{"hop", cmd}, args...)...)
			if code != 2 || r["scope"] != "hop" || r["data"] != nil || strings.Contains(raw, "must-not-run") {
				t.Fatal(cmd, code)
			}
		}
	}
}

func TestHopPathArguments(t *testing.T) {
	for _, args := range [][]string{
		{"prepare", "--port", "65532", "--paths", "reverse"},
		{"prepare", "--port", "38540", "--reverse", "--paths", "reverse"},
		{"prepare", "--port", "38540", "--paths", "direct,reverse"},
		{"prepare", "--port", "38540", "--paths", "reverse,reverse"},
		{"prepare", "--port", "38540", "--auto-return"},
		{"verify", "--id", "abc", "--paths", "reverse"},
	} {
		code, r, _ := invoke(t, append([]string{"hop", args[0], "--home", "/private"}, args[1:]...)...)
		if code != 2 || r["scope"] != "hop" {
			t.Fatal(args, code)
		}
	}
}
