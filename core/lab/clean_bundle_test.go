package lab

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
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
	t.Run("H12-revoke", func(t *testing.T) { testRevokeSessions(t, ctx, engine) })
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
				t.Run("nas-clean-restore", func(t *testing.T) { testNASRestore(t, ed, snap.Record.Sequence, engine) })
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
				if profile == "home" {
					t.Run("catalog-history", func(t *testing.T) { testCatalogHistory(t, ctx, st, backend, engine) })
				}
				if profile == "wizard" {
					t.Run("feed-history", func(t *testing.T) { testFeedHistory(t, st, backend, engine) })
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
func testPriorityController(t *testing.T, ctx context.Context, engine, home string, checks ...func()) {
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
			if strings.Contains(string(config), "warren-group-video") {
				video := groupGate{id: "video", name: "warren-group-video"}
				chat := groupGate{id: "chat", name: "warren-group-chat"}
				for _, g := range []groupGate{video, chat} {
					if v, e := g.selection(home); v != "REJECT" || e != nil {
						t.Fatal("unverified gate open", e)
					}
					if e := g.set(home, true); e != nil {
						t.Fatal(e)
					}
				}
				socket := filepath.Join(home, "run/controller.sock")
				selected := panelSelection(socket, []routing.Group{{ID: "video", Members: []string{"de"}}, {ID: "chat", Members: []string{"ch"}}, {ID: "general", Members: []string{"exit-main"}}, {ID: "aitools", Members: []string{"exit-ai"}}})
				if len(selected) != 4 || selected["video"] != "de" || selected["chat"] != "ch" || !video.validChoice(proxySnapshot(socket)[video.name]) {
					t.Fatal("incomplete live group overview")
				}
				testGeoSelector(t, home)
				for _, check := range checks {
					check()
				}
				if e := video.set(home, false); e != nil {
					t.Fatal(e)
				}
				if v, e := chat.selection(home); e != nil || v != "grp-chat" {
					t.Fatal("chat changed", e)
				}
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

// Exercise real Mihomo trackers without a WAN. The two control paths bypass
// the gate, including a probe using the same group as the revoked client.
func testRevokeSessions(t *testing.T, ctx context.Context, engine string) {
	home := t.TempDir()
	if err := os.Mkdir(filepath.Join(home, "run"), 0700); err != nil {
		t.Fatal(err)
	}
	const target = "127.0.0.1:19000"
	tcp, err := net.Listen("tcp4", target)
	if err != nil {
		t.Fatal(err)
	}
	defer tcp.Close()
	go func() {
		for {
			c, err := tcp.Accept()
			if err != nil {
				return
			}
			go func() { defer c.Close(); _, _ = io.Copy(c, c) }()
		}
	}()
	udp, err := net.ListenPacket("udp4", target)
	if err != nil {
		t.Fatal(err)
	}
	defer udp.Close()
	go func() {
		var b [128]byte
		for {
			n, addr, err := udp.ReadFrom(b[:])
			if err != nil {
				return
			}
			_, _ = udp.WriteTo(b[:n], addr)
		}
	}()
	listener := func(name, port, proxy string) map[string]any {
		return map[string]any{"name": name, "type": "tunnel", "listen": "127.0.0.1", "port": port,
			"network": []string{"tcp", "udp"}, "target": target, "proxy": proxy}
	}
	config := map[string]any{
		"external-controller-unix": "run/controller.sock", "find-process-mode": "off",
		"proxy-groups": []any{
			map[string]any{"name": "grp-aitools", "type": "select", "proxies": []string{"DIRECT"}},
			map[string]any{"name": "grp-video", "type": "select", "proxies": []string{"DIRECT"}},
			map[string]any{"name": "warren-group-video", "type": "select", "proxies": []string{"REJECT", "grp-video"}},
			map[string]any{"name": routing.PriorityGate, "type": "select", "proxies": []string{"REJECT", "grp-aitools"}},
		},
		"listeners": []any{listener("client", "19001", routing.PriorityGate), listener("control", "19002", "DIRECT"), listener("probe", "19003", "grp-aitools"), listener("video", "19004", "warren-group-video")},
	}
	path := filepath.Join(home, "mihomo.yaml")
	if err = os.WriteFile(path, pretty(config), 0600); err != nil {
		t.Fatal(err)
	}
	cmd := exec.CommandContext(ctx, engine, "-d", home, "-f", path)
	cmd.Stdout, cmd.Stderr = os.Stdout, os.Stderr
	if err = cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = cmd.Process.Kill(); _ = cmd.Wait() }()
	for i := 0; i < 60 && !controllerReady(home, PatchedEngineVersion); i++ {
		time.Sleep(50 * time.Millisecond)
	}
	gate := func(open bool) {
		t.Helper()
		if err := setPriority(home, "aitools", open); err != nil {
			t.Fatal(err)
		}
	}
	dial := func(network, port string) net.Conn {
		t.Helper()
		c, err := net.DialTimeout(network, "127.0.0.1:"+port, time.Second)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { c.Close() })
		return c
	}
	echo := func(c net.Conn, want bool) {
		t.Helper()
		_ = c.SetDeadline(time.Now().Add(time.Second))
		var buf [1]byte
		_, err := c.Write([]byte{42})
		if err == nil {
			_, err = io.ReadFull(c, buf[:])
		}
		if (err == nil && buf[0] == 42) != want {
			t.Errorf("%s %s echo want=%t err=%v", c.LocalAddr().Network(), c.RemoteAddr(), want, err)
		}
	}
	video := groupGate{id: "video", name: "warren-group-video"}
	if e := video.set(home, true); e != nil {
		t.Fatal(e)
	}
	vTCP, vUDP := dial("tcp", "19004"), dial("udp", "19004")
	echo(vTCP, true)
	echo(vUDP, true)
	gate(true)
	aiTCP, aiUDP := dial("tcp", "19001"), dial("udp", "19001")
	control, probe := dial("tcp", "19002"), dial("tcp", "19003")
	for _, c := range []net.Conn{aiTCP, aiUDP, control, probe} {
		echo(c, true)
	}
	gate(false)
	echo(aiTCP, false)
	echo(aiUDP, false)
	echo(dial("tcp", "19001"), false)
	echo(control, true)
	echo(probe, true)
	gate(true)
	echo(vTCP, true)
	echo(vUDP, true)
	aiTCP, aiUDP = dial("tcp", "19001"), dial("udp", "19001")
	echo(aiTCP, true)
	echo(aiUDP, true)
	// Force expiry with both protocols live. Only the video gate may drain.
	_, stateGeo := geoFixture(time.Now())
	video.geo = &routing.GeoPolicy{Candidates: []string{"spare"}, Auto: true, GeoFilterConfig: routing.GeoFilter{Countries: []string{"DE"}}}
	video.ips = []string{"203.0.113.32"}
	if e := stateGeo.authorize(video, grant(stateGeo), time.Now()); e != nil {
		t.Fatal(e)
	}
	stateGeo.selected = stateGeo.samples[1]
	stateGeo.lease.Until = time.Now()
	if e := stateGeo.apply(video, home, time.Now(), false); e != nil {
		t.Fatal(e)
	}
	echo(vTCP, false)
	echo(vUDP, false)
	echo(aiTCP, true)
	echo(aiUDP, true)
	if e := video.set(home, true); e != nil {
		t.Fatal(e)
	}
	echo(dial("tcp", "19004"), true)
	echo(dial("udp", "19004"), true)
}

// No hardware changes. Compare two stored generations, then restore the feed
// alone on top of a later personal edit, using the operator's rollback path.
func testFeedHistory(t *testing.T, store *state.Store, b *PersistentBackend, engine string) {
	read := func() (*editor, state.Record) {
		t.Helper()
		snap, e := store.Status()
		if e != nil {
			t.Fatal(e)
		}
		ed, e := openEditor(store, b, snap.Record)
		if e != nil {
			t.Fatal(e)
		}
		return ed, snap.Record
	}
	ed, r := read()
	f := subscription{ID: "sources", Source: "domain-suffix", URL: "https://example.org/list", Hours: 24, Updated: 1700000000, Via: "wan", Phase: "normal"}
	save := func(op, domain string) string {
		t.Helper()
		if _, e := ed.changeFeed(op, f, feedRows{f.ID: {domain}}); e != nil {
			t.Fatal(e)
		}
		next, e := ed.build(PanelChange{Sequence: r.Sequence, Feed: &feedAction{Op: op, ID: f.ID}})
		if e != nil {
			t.Fatal(e)
		}
		g, e := next.stage(store, engine, r.Revision)
		if e != nil {
			t.Fatal(e)
		}
		if e = store.Verify(g.ID); e != nil {
			t.Fatal(e)
		}
		return g.ID
	}
	previous := save("add", "before.example.org")
	ed, r = read()
	if len(ed.feeds) != 1 || ed.feeds[0] != f {
		t.Fatal("lost source policy")
	}
	for content, want := range map[string]string{"before.example.org": "unchanged", "after.example.org": "review", "<html>": "failed"} {
		got := b.refreshFeed(t.Context(), store, state.NewCoordinator(store, &feedPlatform{}), r, f, time.Now(), func(context.Context, string, string) ([]byte, error) { return []byte(content), nil })
		if got != want {
			t.Fatal("scheduler", got, want)
		}
	}
	if e := ed.lists([]PanelList{{ID: "proxy", Operation: "add", Text: "personal.example.org"}}); e != nil {
		t.Fatal(e)
	}
	f.Updated++
	save("refresh", "after.example.org")
	ed, r = read()
	r.Previous = previous
	delta, e := ed.panelFeed(store, r, b.root, "", "", feedAction{Op: "restore", ID: f.ID})
	if e != nil || delta.Removed != 1 || delta.Added != 1 || ed.feeds[0].Hours != 0 || ed.contents[f.ID][0] != "before.example.org" || !slices.Contains(ed.contents["proxy"], "personal.example.org") {
		t.Fatal("isolated restore", e)
	}
	platform := &feedPlatform{}
	coord := state.NewCoordinator(store, platform)
	if err := coord.Apply(r.Revision); err != nil {
		t.Fatal(err)
	}
	ed, r = read()
	update := func(data string) string {
		return b.refreshFeed(t.Context(), store, coord, r, ed.feeds[0], time.Now(), func(context.Context, string, string) ([]byte, error) { return []byte(data), nil })
	}
	if got := update("after.example.org\nadded.example.org"); got != "updated" {
		t.Fatal("scheduled apply", got)
	}
	ed, r = read()
	if !slices.Contains(ed.contents[f.ID], "added.example.org") || !slices.Contains(ed.contents["proxy"], "personal.example.org") {
		t.Fatal("lost personal edit")
	}
	active := r.Active
	platform.fail = true
	if got := update("after.example.org\nadded.example.org\nrejected.example.org"); got != "failed" {
		t.Fatal("unconfirmed update", got)
	}
	ed, r = read()
	if r.Active != active || r.Pending != nil || slices.Contains(ed.contents[f.ID], "rejected.example.org") {
		t.Fatal("feed rollback")
	}
	if r.Active == r.Desired || !b.feedCanStage(r) {
		t.Fatal("automatic rollback paused all subscriptions")
	}
	if got := update("after.example.org\nadded.example.org\nretry.example.org"); got != "updated" {
		t.Fatal("retry after rollback", got)
	}
	ed, r = read()
	if r.Active != r.Desired || !slices.Contains(ed.contents[f.ID], "retry.example.org") || slices.Contains(ed.contents[f.ID], "rejected.example.org") {
		t.Fatal("retry used rejected content")
	}
	save("refresh", "manual.example.org")
	_, r = read()
	if b.feedCanStage(r) {
		t.Fatal("scheduler can replace a manual draft")
	}
}

// The isolated bundle has no firewall privileges. Exercise the real journal
// with a platform stub that can fail its first post-activation check.
type feedPlatform struct{ fail bool }

func (*feedPlatform) Check(state.View) error    { return nil }
func (*feedPlatform) Hold() error               { return nil }
func (*feedPlatform) Activate(state.View) error { return nil }
func (*feedPlatform) Disable() error            { return nil }
func (p *feedPlatform) Probe(state.View) error {
	if p.fail {
		p.fail = false
		return errors.New("injected rejection")
	}
	return nil
}
