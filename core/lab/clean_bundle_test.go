package lab

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"warren/core/routing"
	"warren/core/state"
)

// Test the two packaged Linux executables together with synthetic inputs only.
// The host runner creates a scratch container without routes, mounts or capabilities.
func TestCleanBundle(t *testing.T) {
	if os.Getenv("WARREN_CLEAN_LAB") != "1" {
		t.Skip("только изолированная проверка комплекта R5S")
	}
	if _, err := os.Stat("/.dockerenv"); err != nil {
		t.Fatal("нужен контейнер Docker")
	}
	status, err := os.ReadFile("/proc/self/status")
	if err != nil || !strings.Contains(string(status), "CapEff:\t0000000000000000") {
		t.Fatal("нужен cap-drop=ALL")
	}
	routes, err := os.ReadFile("/proc/net/route")
	if err != nil || len(strings.Split(strings.TrimSpace(string(routes)), "\n")) != 1 {
		t.Fatal("нужен network=none")
	}

	// A detached native worker survives its launcher and reports failure
	// without a real device binding. No platform operations are possible here.
	t.Run("panel-worker", func(t *testing.T) {
		reply, e := panelLaunch(1, strings.Repeat("a", 32), true)
		if e != nil {
			t.Fatal(e)
		}
		job := reply["job"].(string)
		for range 100 {
			progress, e := PanelProgress(job)
			if e != nil {
				t.Fatal(e)
			}
			if progress["result"] == "failed" {
				return
			}
			if progress["result"] != "running" {
				t.Fatal("unexpected activation")
			}
			time.Sleep(20 * time.Millisecond)
		}
		t.Fatal("no worker result")
	})
	const core, engine = "/bin/warren-core", "/bin/mihomo"
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	run := func(bin string, args ...string) []byte {
		t.Helper()
		out, e := exec.CommandContext(ctx, bin, args...).Output()
		if e != nil {
			t.Fatalf("%s %s: %v", bin, args[0], e)
		}
		return out
	}
	for _, profile := range []string{"split", "home", "wizard"} {
		t.Run(profile, func(t *testing.T) {
			example := profile
			if profile == "wizard" {
				example = "split"
			}
			dir := splitFixture(t, "/examples/"+example)
			if profile == "home" {
				path := filepath.Join(dir, "routing.json")
				raw, err := os.ReadFile(path)
				if err != nil {
					t.Fatal(err)
				}
				var m routing.Model
				if err = json.Unmarshal(raw, &m); err != nil {
					t.Fatal(err)
				}
				m.Settings.DNS.Nameservers = []string{"https://192.0.2.53/dns-query"}
				if err = os.WriteFile(path, pretty(m), 0600); err != nil {
					t.Fatal(err)
				}
			}
			run(core, "split", "plan", "--input-dir", dir)
			s, err := LoadSplit(dir)
			if err != nil {
				t.Fatal(err)
			}
			if profile == "wizard" {
				s = wizardFixture(t)
			}
			parent := t.TempDir()
			if err = os.Chmod(parent, 0700); err != nil {
				t.Fatal(err)
			}
			root := filepath.Join(parent, "routing-generations")
			pin := strings.Repeat("a", 64)
			stop := errors.New("injected platform refusal")
			_, err = s.initialize(root, engine, pin, func(Binding, string, state.View) error { return stop })
			if !errors.Is(err, stop) {
				t.Fatal("wrong preflight failure", err)
			}
			if entries, err := os.ReadDir(parent); err != nil || len(entries) != 0 {
				t.Fatal("partial install")
			}
			g, err := s.initialize(root, engine, pin, func(b Binding, tmp string, v state.View) error {
				p := &PersistentBackend{binding: b, root: tmp}
				home := filepath.Join(parent, "syntax")
				if err := p.workspace(v, home); err != nil {
					return err
				}
				run(engine, "-t", "-d", home, "-f", filepath.Join(home, "mihomo.yaml"))
				if profile == "home" {
					testPriorityController(t, ctx, engine, home)
				}
				return nil
			})
			if err != nil {
				t.Fatal(err)
			}
			run(core, "store", "verify", "--root", root, "--generation", g.ID)
			run(engine, "-warren-cache-check", filepath.Join(root, "cache", "cache.db"))
			st, err := state.Open(root)
			if err != nil {
				t.Fatal(err)
			}
			snap, err := st.Status()
			if err != nil || snap.Record.Enabled || snap.Record.Active != "" || snap.Record.Pending != nil || snap.Record.Desired != g.ID || snap.Record.Revision != 1 {
				t.Fatal("first generation must be staged and disabled")
			}
			if profile == "wizard" || profile == "home" {
				b := s.binding
				b.DeviceIdentity = pin
				b.Installation = snap.Record.Installation
				backend := &PersistentBackend{binding: b, root: root}
				ed, e := openEditor(st, backend, snap.Record)
				if e != nil {
					t.Fatal(e)
				}
				next, e := ed.build(PanelChange{Sequence: snap.Record.Sequence, Lists: []PanelList{{ID: "proxy", Operation: "add", Text: "added.example.org"}}, Groups: []PanelGroup{{Group: "general", Allowed: []string{"203.0.113.88"}}}})
				if e != nil {
					t.Fatal(e)
				}
				gen, e := next.stage(st, engine, 1)
				if e != nil {
					t.Fatal(e)
				}
				if e = st.Verify(gen.ID); e != nil {
					t.Fatal(e)
				}
				before, e := backend.forGeneration(g.ID)
				if e != nil {
					t.Fatal(e)
				}
				after, e := backend.forGeneration(gen.ID)
				if e != nil {
					t.Fatal(e)
				}
				old, _ := before.binding.expectedExits()
				if old[0] == "203.0.113.88" || after.binding.ExpectedIPv4s[0] != "203.0.113.88" {
					t.Fatal("lost versioned policy")
				}
				if _, e = next.stage(st, engine, 2); e == nil {
					t.Fatal("stale edit")
				}
			}
			if _, err = s.initialize(root, engine, pin, nil); err == nil {
				t.Fatal("overwrote store")
			}
		})
	}
	tmp := t.TempDir()
	creds, bundle, store := filepath.Join(tmp, "credentials"), filepath.Join(tmp, "plan"), filepath.Join(tmp, "store")
	if err = os.Mkdir(creds, 0700); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"lab-main", "lab-ai"} {
		data := pretty(map[string]any{"schema_version": 1, "uuid": "deadc0de-1234-4234-8234-123456789abc",
			"server_name": "origin.example.test", "public_key": strings.Repeat("A", 43), "short_id": "0123456789abcdef",
			"client_fingerprint": "chrome", "flow": "xtls-rprx-vision", "packet_encoding": "xudp"})
		if err = os.WriteFile(filepath.Join(creds, name+".json"), data, 0600); err != nil {
			t.Fatal(err)
		}
	}
	run(core, "route", "plan", "--config", "/examples/routing-policy.json", "--lists-dir", "/examples/lists",
		"--credentials-dir", creds, "--output-dir", bundle)
	run(core, "store", "init", "--root", store)
	out := run(core, "store", "stage", "--root", store, "--bundle", bundle, "--engine", engine,
		"--engine-build", PatchedEngineVersion, "--engine-sha256", PatchedEngineSHA256, "--expected-revision", "0")
	var reply struct {
		Data struct {
			Generation struct{ ID string }
			Ready      bool `json:"ready_to_apply"`
		}
	}
	if json.Unmarshal(out, &reply) != nil || reply.Data.Ready || reply.Data.Generation.ID == "" {
		t.Fatal("неверный результат staging")
	}
	run(core, "store", "verify", "--root", store, "--generation", reply.Data.Generation.ID)
	run(engine, "-t", "-d", bundle, "-f", filepath.Join(bundle, "mihomo.yaml"))
	cmd := exec.CommandContext(ctx, engine, "-d", bundle, "-f", filepath.Join(bundle, "mihomo.yaml"))
	if err = cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() { cancel(); cmd.Wait() }()
	for i := 0; i < 80; i++ {
		if controllerReady(bundle, PatchedEngineVersion) {
			t.Log("обе ARM64-программы, plan/stage/verify, синтаксис и /version проверены")
			return
		}
		time.Sleep(100 * time.Millisecond)
	}
	t.Fatal("контроллер не подтвердил готовность")
}

// Bind DNS only on the container loopback. Test the actual runtime selector
// client, including membership checks and readback after both transitions.
func testPriorityController(t *testing.T, ctx context.Context, engine, home string) {
	path := filepath.Join(home, "mihomo.yaml")
	config, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(path, []byte(strings.ReplaceAll(string(config), "192.0.2.1:1053", "127.0.0.1:1053")), 0600); err != nil {
		t.Fatal(err)
	}
	cmd := exec.CommandContext(ctx, engine, "-d", home, "-f", path)
	if err = cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = cmd.Process.Kill(); _ = cmd.Wait() }()
	for i := 0; i < 60; i++ {
		if controllerReady(home, PatchedEngineVersion) {
			choice, err := prioritySelection(home, "aitools")
			if err != nil || choice != "REJECT" {
				t.Fatal("incorrect initial choice", choice, err)
			}
			for _, allowed := range []bool{true, false} {
				if err = setPriority(home, "aitools", allowed); err != nil {
					t.Fatal(err)
				}
			}
			return
		}
		time.Sleep(100 * time.Millisecond)
	}
	t.Fatal("selector controller unavailable")
}
