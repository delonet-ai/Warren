package lab

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"warren/core/routing"
)

func TestHomeEdits(t *testing.T) {
	dir := splitFixture(t, "../../docs/warren-next/examples/home")
	s, err := LoadSplit(dir)
	if err != nil {
		t.Fatal(err)
	}
	parent := t.TempDir()
	changes := filepath.Join(parent, "changes.json")
	run := func(in string, profile *Split, c splitChanges, ok bool) (*Split, string) {
		t.Helper()
		if err := os.WriteFile(changes, pretty(c), 0600); err != nil {
			t.Fatal(err)
		}
		out := filepath.Join(t.TempDir(), "profile")
		next, err := profile.Edit(in, changes, out)
		if ok != (err == nil) {
			t.Fatalf("success=%v err=%v", ok, err)
		}
		if !ok {
			if _, err := os.Stat(out); !os.IsNotExist(err) {
				t.Fatal("partial edit")
			}
		}
		return next, out
	}
	ep := routing.Endpoint{ID: "second", Owner: "user", Type: "vless-reality", Server: "203.0.113.27", Port: 443, CredentialRef: "lab-main"}
	g := routing.Group{ID: "general", Owner: "user", Mode: "select", Members: []string{"exit-main", "second"}, OnUnavailable: "block"}
	off := false
	c := splitChanges{Version: 1, Expected: s.plan.CandidateHash, Full: &off, Exits: []routing.Endpoint{ep}, Groups: []routing.Group{g}, Select: []selection{{"general", "second"}}, Lists: []listChange{
		{ID: "proxy", Add: []string{"EXTRA.EXAMPLE.TEST."}, Remove: []string{"common.example.test"}},
		{ID: "proxy-ip", Add: []string{"192.0.2.8/24"}},
	}}
	next, out := run(dir, s, c, true)
	if !slices.Contains(next.prepared.Entries("proxy"), "extra.example.test") || slices.Contains(next.prepared.Entries("proxy"), "common.example.test") || !slices.Contains(next.prepared.Entries("proxy-ip"), "192.0.2.0/24") {
		t.Fatal("normalization")
	}
	for _, r := range next.plan.Model.Rules {
		if r.Phase == "device" {
			t.Fatal("device not disabled")
		}
	}
	for _, g := range next.plan.Model.Groups {
		if g.ID == "general" && g.Members[0] != "second" {
			t.Fatal("selection lost")
		}
	}
	run(out, next, c, false)
	on := true
	g.Mode = "urltest"
	g.ProbeURL = "https://health.example.test/"
	c = splitChanges{Version: 1, Expected: next.plan.CandidateHash, Full: &on, Groups: []routing.Group{g}}
	auto, autoDir := run(out, next, c, true)
	if !strings.Contains(string(auto.files["mihomo.yaml"]), "url-test") {
		t.Fatal("url-test")
	}
	run(autoDir, auto, splitChanges{Version: 1, Expected: auto.plan.CandidateHash, Remove: []string{"second"}}, true)
	if orig, e := LoadSplit(dir); e != nil || orig.plan.CandidateHash != s.plan.CandidateHash {
		t.Fatal("original changed")
	}
	for _, bad := range []splitChanges{
		{Select: []selection{{"aitools", "exit-main"}}},
		{Remove: []string{"exit-ai"}},
		{Lists: []listChange{{ID: "aitools", Add: []string{"one.test\ntwo.test"}}}},
		{Lists: []listChange{{ID: "proxy-ip", Remove: []string{"198.51.100.0/24"}}}},
	} {
		bad.Version = 1
		bad.Expected = s.plan.CandidateHash
		run(dir, s, bad, false)
	}
	order := 20
	add := listChange{ID: "custom", Create: &routing.List{ID: "custom", Kind: "domain-suffix", Owner: "user", PathRef: "custom.txt"}, Rule: &routing.Rule{ID: "extra", Owner: "user", Order: &order, ListRef: "custom", Phase: "priority", Action: "route", GroupRef: "aitools"}, Add: []string{"my.example.test"}}
	extra, extraDir := run(dir, s, splitChanges{Version: 1, Expected: s.plan.CandidateHash, Lists: []listChange{add}}, true)
	removed, _ := run(extraDir, extra, splitChanges{Version: 1, Expected: extra.plan.CandidateHash, Lists: []listChange{{ID: "custom", Delete: true}}}, true)
	if removed.plan.CandidateHash != s.plan.CandidateHash {
		t.Fatal("delete did not restore policy")
	}
	for _, data := range []string{"<html>bad</html>", "# empty", "new.example.test"} {
		file := "update.txt"
		if err = os.WriteFile(filepath.Join(parent, file), []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
		imp := &listImport{File: file, Published: time.Now().UTC().Format(time.RFC3339), MaxHours: 24}
		c = splitChanges{Version: 1, Expected: s.plan.CandidateHash, Lists: []listChange{{ID: "aitools", Import: imp}}}
		run(dir, s, c, false)
		imp.SHA256 = fmt.Sprintf("%x", sha256.Sum256([]byte(data)))
		run(dir, s, c, strings.HasPrefix(data, "new"))
		imp.Published = "2020-01-01T00:00:00Z"
		run(dir, s, c, false)
	}
}

func TestHomeIsolation(t *testing.T) {
	dir := splitFixture(t, "../../docs/warren-next/examples/home")
	s, e := LoadSplit(dir)
	if e != nil {
		t.Fatal(e)
	}
	b := s.binding
	b.Installation = strings.Repeat("0", 32)
	b.PriorityIPv4s = []string{b.ExpectedIPv4}
	if b.validate() == nil {
		t.Fatal("shared egress")
	}
	m := s.plan.Model
	m.Endpoints[0].Server = m.Endpoints[1].Server
	if err := os.WriteFile(filepath.Join(dir, "routing.json"), pretty(m), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadSplit(dir); err == nil {
		t.Fatal("aliases of the same credentials")
	}
	m.Groups[0].Members = m.Groups[1].Members
	if validateSplitGroups(m, s.binding) == nil {
		t.Fatal("shared member")
	}
	if strings.Contains(string(pretty(s.Summary())), s.binding.PriorityIPv4s[0]) {
		t.Fatal("leaked IP")
	}
}

func TestPriorityReadback(t *testing.T) {
	var active, ignore atomic.Bool
	ctrl := versionServer(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/connections" && r.Method == "GET" {
			if active.Load() {
				t.Error("read sessions before closing gate")
			}
			fmt.Fprint(w, `{"connections":null}`)
			return
		}
		if r.URL.Path != priorityAPI {
			http.NotFound(w, r)
			return
		}
		if r.Method == "PUT" {
			var put struct{ Name string }
			if json.NewDecoder(r.Body).Decode(&put) != nil {
				w.WriteHeader(400)
				return
			}
			if !ignore.Load() {
				active.Store(put.Name == "grp-aitools")
			}
			w.WriteHeader(204)
			return
		}
		now := "REJECT"
		if active.Load() {
			now = "grp-aitools"
		}
		json.NewEncoder(w).Encode(map[string]any{"now": now, "all": []string{"REJECT", "grp-aitools"}})
	})
	home := filepath.Join(ctrl.home, "engine")
	if setPriority(home, "general", true) == nil {
		t.Fatal("wrong group")
	}
	if setPriority(home, "aitools", true) != nil || !active.Load() {
		t.Fatal("open")
	}
	if setPriority(home, "aitools", false) != nil || active.Load() {
		t.Fatal("close")
	}
	ignore.Store(true)
	if setPriority(home, "aitools", true) == nil {
		t.Fatal("204 alone is not confirmation")
	}
}

func TestPriorityProbeCadence(t *testing.T) {
	var loop supervisorState
	now := time.Unix(123, 0)
	for _, tc := range []struct {
		allowed bool
		seconds time.Duration
	}{{false, 2}, {false, 4}, {false, 8}, {false, 10}, {false, 10}, {true, 20}, {false, 2}} {
		loop.schedulePriority(now, tc.allowed)
		if got := loop.nextPriority.Sub(now); got != tc.seconds*time.Second {
			t.Fatalf("next probe in %s, want %ds", got, tc.seconds)
		}
		now = loop.nextPriority
	}
	loop.invalidatePriority()
	if !loop.nextPriority.IsZero() || loop.priorityRetry != 0 || loop.discardPriority {
		t.Fatal("old retry schedule carried across recovery")
	}
}

func TestPrioritySupervisorRejectsStaleChecks(t *testing.T) {
	store, p, runner, g := bootFixture(t)
	p.binding.PriorityGroup = "aitools"
	snap, err := store.Status()
	if err != nil {
		t.Fatal(err)
	}
	obs := observer{PID: 12345, Generation: g.ID}
	for _, probe := range []priorityResult{
		{g.ID, 12345, snap.Record.Sequence + 1, true},
		{g.ID, 12346, snap.Record.Sequence, true},
		{"other", 12345, snap.Record.Sequence, true},
	} {
		ch := make(chan priorityResult, 1)
		ch <- probe
		loop := supervisorState{gateLoop: gateLoop{priority: ch}}
		if err = p.supervisePriority(store, &loop, snap.Record, obs, time.Now()); err != nil || loop.priority != nil || !loop.nextPriority.IsZero() || !runner.capture {
			t.Fatal("stale result", err)
		}
	}
	// A short outage may preserve the PID, generation and sequence.
	old := make(chan priorityResult, 1)
	loop := supervisorState{gateLoop: gateLoop{priority: old}}
	loop.invalidatePriority()
	if err = p.supervisePriority(store, &loop, snap.Record, obs, time.Now()); err != nil || loop.priority != old {
		t.Fatal("overlapping probes during recovery", err)
	}
	old <- priorityResult{g.ID, obs.PID, snap.Record.Sequence, true}
	if err = p.supervisePriority(store, &loop, snap.Record, obs, time.Now()); err != nil || loop.priority != nil || loop.discardPriority || !runner.capture {
		t.Fatal("accepted pre-outage result", err)
	}
	// Valid result but a missing controller must leave capture held.
	ch := make(chan priorityResult, 1)
	ch <- priorityResult{g.ID, 12345, snap.Record.Sequence, false}
	if err = p.supervisePriority(store, &supervisorState{gateLoop: gateLoop{priority: ch}}, snap.Record, obs, time.Now()); err == nil || runner.capture || !runner.table {
		t.Fatal("unconfirmed controller did not hold", err)
	}
}

func TestPrivateProfileMatrix(t *testing.T) {
	s, err := LoadSplit(splitFixture(t, "../../docs/warren-next/examples/home"))
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "matrix.json")
	m := splitMatrix{Version: 1, Expected: s.plan.CandidateHash, Cases: []splitCase{
		{Query: routing.Query{Source: "192.0.2.42", Domain: "llm.example.test", Destination: "203.0.113.44"}, State: "matched", Action: "route", Group: "aitools"},
		{Query: routing.Query{Source: "192.0.2.43", Domain: "private.example.test"}, State: "unmanaged"},
		{Query: routing.Query{Source: "192.0.2.42", Destination: "203.0.113.44"}, State: "unknown"},
	}}
	check := func(ok bool) {
		t.Helper()
		if err := os.WriteFile(path, pretty(m), 0600); err != nil {
			t.Fatal(err)
		}
		result, err := s.CheckMatrix(path)
		if ok != (err == nil) {
			t.Fatal(err)
		}
		if ok && result["passed"] != 3 {
			t.Fatal("count")
		}
		if strings.Contains(string(pretty(result)), "example.test") || err != nil && strings.Contains(err.Error(), "example.test") {
			t.Fatal("private domain leaked")
		}
	}
	check(true)
	m.Cases[0].Group = "general"
	check(false)
	m.Cases[0].Group = "aitools"
	m.Expected = "stale"
	check(false)
	m.Expected = s.plan.CandidateHash
	m.Cases = nil
	check(false)
}

func TestPriorityRevokeReadback(t *testing.T) {
	const id = "b4b756a8-d83c-4912-8e63-60f93271cf17"
	const live = `{"connections":[{"id":"` + id + `","chains":["ep-ai","grp-aitools","warren-priority"]}]}`
	for _, tc := range []struct {
		name, initial, after string
		status               int
		wantDeletes          int32
		wantErr              bool
	}{
		{"stale tracker", live, live, 204, 1, true},
		{"refused", live, "", 500, 1, true},
		{"missing list", `{}`, "", 0, 0, true},
		{"unknown chain", `{"connections":[{}]}`, "", 0, 0, true},
		{"invalid ID", strings.Replace(live, id, "../", 1), "", 0, 0, true},
		{"invalid readback", live, `{}`, 204, 1, true},
		{"large snapshot", strings.Replace(live, `"id"`, `"metadata":"`+strings.Repeat("a", 70000)+`","id"`, 1), `{"connections":[]}`, 204, 1, false},
		{"lookalike and probe", `{"connections":[{"chains":["grp-aitools"]},{"chains":["warren-priority-copy"]}]}`, "", 0, 0, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var deletes atomic.Int32
			ctrl := versionServer(t, func(w http.ResponseWriter, r *http.Request) {
				switch {
				case r.Method == "GET" && r.URL.Path == "/connections":
					if deletes.Load() == 0 {
						fmt.Fprint(w, tc.initial)
					} else {
						fmt.Fprint(w, tc.after)
					}
				case r.Method == "DELETE" && r.URL.Path == "/connections/"+id && tc.status != 0:
					deletes.Add(1)
					w.WriteHeader(tc.status)
				default:
					t.Error("unexpected controller operation")
					http.NotFound(w, r)
				}
			})
			err := revokePriority(filepath.Join(ctrl.home, "engine"))
			if (err != nil) != tc.wantErr || deletes.Load() != tc.wantDeletes {
				t.Fatalf("err=%v deletes=%d", err, deletes.Load())
			}
		})
	}
}
