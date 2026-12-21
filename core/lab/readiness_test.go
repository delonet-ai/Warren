package lab

import (
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"warren/core/routing"
	"warren/core/state"
)

// Use a real HTTP client over a private Unix socket. Keep the path short on macOS.
func versionServer(t *testing.T, handler http.HandlerFunc) *Controller {
	t.Helper()
	dir, err := os.MkdirTemp("/tmp", "w3-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	run := filepath.Join(dir, "engine", "run")
	if err = os.MkdirAll(run, 0700); err != nil {
		t.Fatal(err)
	}
	l, err := net.Listen("unix", filepath.Join(run, "controller.sock"))
	if err != nil {
		t.Fatal(err)
	}
	srv := &http.Server{Handler: handler}
	go srv.Serve(l)
	t.Cleanup(func() { srv.Close() })
	return &Controller{home: dir, spec: Spec{EngineVersion: PatchedEngineVersion}}
}

const versionOK = `{"meta":true,"version":"` + PatchedEngineVersion + `"}`

func TestVersionControllerRequiresDirectResponse(t *testing.T) {
	for _, tc := range []struct {
		name string
		code int
		body string
		want bool
	}{
		{"pinned", 200, versionOK, true},
		{"no-content", 204, "", false},
		{"redirect", 302, "", false},
		{"duplicate-version", 200, `{"version":"other",` + versionOK[1:], false},
		{"wrong-field-case", 200, strings.Replace(versionOK, "version", "Version", 1), false},
		{"wrong-engine", 200, strings.Replace(versionOK, "true", "false", 1), false},
		{"truncated-after-limit", 200, versionOK + strings.Repeat(" ", 65536) + "{}", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := versionServer(t, func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path != "/version" {
					io.WriteString(w, versionOK)
					return
				}
				if tc.code == 302 {
					w.Header().Set("Location", "/other")
				}
				w.WriteHeader(tc.code)
				io.WriteString(w, tc.body)
			})
			if c.engineReady() != tc.want {
				t.Fatal("unexpected controller readiness")
			}
		})
	}
}

func TestNoContentAfterCaptureRollsBack(t *testing.T) {
	s, in, p, runner := persistentFixture(t)
	base, err := s.Stage(in)
	if err != nil {
		t.Fatal(err)
	}
	coord := state.NewCoordinator(s, admittedFake{p})
	if err = coord.Apply(1); err != nil {
		t.Fatal(err)
	}
	in.ExpectedRevision = 1
	next, err := s.Stage(in)
	if err != nil {
		t.Fatal(err)
	}
	var requests atomic.Int32
	ctrl := versionServer(t, func(w http.ResponseWriter, r *http.Request) {
		if requests.Add(1) == 2 {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		io.WriteString(w, versionOK)
	})
	ready := p.ready
	p.ready = func(v state.View) bool {
		return ready(v) && (v.ID != next.ID || ctrl.engineReady())
	}
	err = coord.Apply(2)
	if err == nil || routing.ExitCode(err) != 4 || requests.Load() != 2 {
		t.Fatalf("expected rejection after the second probe, got %v, probes=%d", err, requests.Load())
	}
	snap, err := s.Status()
	if err != nil {
		t.Fatal(err)
	}
	r := snap.Record
	if r.Pending != nil || r.Active != base.ID || r.Desired != next.ID || r.Last == nil || r.Last.Result != "rolled_back" || r.Protection != "active" || !runner.capture || !runner.table || runner.engine == nil || filepath.Base(runner.engine.Command[2]) != base.ID {
		t.Fatal("previous generation was not restored")
	}
}
