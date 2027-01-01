package remote

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestPairServiceState(t *testing.T) {
	yes, no := true, false
	up := hopObservation{State: "running", Enabled: &yes, ReverseLinks: []int{54321}, Caller: "192.0.2.9"}
	disabled := up
	disabled.Enabled = &no
	down := hopObservation{State: "stopped", Enabled: &no}
	other := up
	other.ReverseLinks = []int{54322}
	for _, tc := range []struct {
		m, e    hopObservation
		err     error
		reverse bool
		want    string
	}{
		{up, up, nil, true, "ready"},
		{disabled, up, nil, true, "degraded"},
		{up, down, nil, false, "degraded"},
		{up, other, nil, true, "degraded"},
		{up, other, nil, false, "ready"},
		{down, down, nil, true, "stopped"},
		{up, up, errSSH, true, "unknown"},
		{hopObservation{State: "running"}, up, nil, true, "unknown"},
	} {
		got := pairHealth(tc.reverse, tc.m, tc.e, tc.err, nil)
		if got.Condition != tc.want || got.Exit.State != tc.e.State {
			t.Fatalf("unexpected pair: %+v", got)
		}
		raw, _ := json.Marshal(got)
		if strings.Contains(string(raw), "192.0.2") || strings.Contains(string(raw), "5432") {
			t.Fatal("private facts leaked")
		}
	}
}

func TestLifecycleIntentAndRepeat(t *testing.T) {
	for _, tc := range []struct {
		from, action, intent, done string
		active                     bool
	}{
		{"verified", "pause", "pausing", "paused", false},
		{"pausing", "pause", "pausing", "paused", true},
		{"paused", "resume", "resuming", "published", false},
		{"paused", "resume", "resuming", "active", true},
		{"resuming", "resume", "resuming", "active", true},
		{"verified", "recover", "recovering", "published", false},
		{"recovering", "recover", "recovering", "active", true},
		{"active", "recover", "recovering", "active", true},
	} {
		p := hopPlan{Persistent: true, Phase: tc.from}
		if tc.active {
			p.Generation = "live"
		}
		intent, done, err := p.transition(tc.action)
		if err != nil || intent != tc.intent || done != tc.done {
			t.Fatal(tc, err)
		}
		p.Phase = intent
		if i, d, e := p.transition(tc.action); e != nil || i != intent || d != done {
			t.Fatal("retry", tc)
		}
	}
	for _, phase := range []string{"prepared", "receiver", "sender", "activating", "restoring", "restored", "removing", "removed", "unknown"} {
		for _, action := range []string{"pause", "resume", "recover"} {
			p := hopPlan{Persistent: true, Phase: phase}
			if _, _, e := p.transition(action); e == nil {
				t.Fatal(phase, action)
			}
		}
	}
	for _, phase := range []string{"paused", "pausing", "resuming"} {
		p := hopPlan{Persistent: true, Phase: phase}
		if _, _, e := p.transition("recover"); e == nil {
			t.Fatal("overrode operator intent", phase)
		}
	}
	for _, action := range []string{"pause", "resume", "recover"} {
		p := hopPlan{Phase: "active"}
		if _, _, e := p.transition(action); e == nil {
			t.Fatal("trial mode", action)
		}
	}
}

func TestPriorReverseAssignmentSurvivesServiceUpgrade(t *testing.T) {
	p := hotFixture(t)
	p.Assignment = p.assignmentFor(reverseV2)
	if !p.matchesAssignment() {
		t.Fatal("cannot recover pre-26.04 pair")
	}
	p.Assignment = p.assignmentFor(reverseV1)
	if !p.matchesAssignment() {
		t.Fatal("cannot recover existing pair")
	}
	p.Port++
	if p.matchesAssignment() {
		t.Fatal("accepted changed resource")
	}
}
