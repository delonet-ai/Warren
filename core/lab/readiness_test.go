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

func TestResolverAnswer(t *testing.T) {
	for _, tc := range []struct {
		body string
		ok   bool
	}{
		{`{"Status":0,"Answer":[{"type":1,"data":"93.184.216.34"}]}`, true},
		{`{"Status":0,"Answer":[{"type":1,"data":"198.18.0.8"}]}`, false},
		{`{"Status":0,"Answer":[{"type":1,"data":"192.168.1.1"}]}`, false},
		{`{"Status":3}`, false},
		{`{"Answer":[{"type":1,"data":"93.184.216.34"}]}`, false},
		{`{"Status":0,"TC":true,"Answer":[{"type":1,"data":"93.184.216.34"}]}`, false},
	} {
		c := versionServer(t, func(w http.ResponseWriter, r *http.Request) {
			if r.Method != "GET" || r.URL.RequestURI() != "/dns/query?name=example.org&type=A" {
				t.Error("unexpected diagnostic")
				return
			}
			io.WriteString(w, tc.body)
		})
		if resolverAnswer(filepath.Join(c.home, "engine")) != tc.ok {
			t.Fatal(tc.body)
		}
	}
}

func TestResolverFresh(t *testing.T) {
	names := make(chan string, 2)
	for _, tc := range []struct {
		fields string
		ok     bool
	}{
		{`"Status":0`, true},
		{`"Status":3`, true},
		{`"Status":2`, false},
		{`"Status":0,"TC":true`, false},
		{`"Status":0,"Answer":[{"Type":1,"Data":"192.0.2.1"}]`, false},
		{`"Status":0,"Question":[]`, false},
		{`"Status":3,"Question":[{"Name":"example.org.","Qtype":1,"Qclass":1}]`, false},
	} {
		c := versionServer(t, func(w http.ResponseWriter, r *http.Request) {
			name := r.URL.Query().Get("name")
			if r.Method != "GET" || r.URL.Path != "/dns/query" || r.URL.Query().Get("type") != "A" || !strings.HasPrefix(name, "wrn-") || !strings.HasSuffix(name, ".example.org") || len(name) != len("wrn-.example.org")+24 {
				t.Error("unexpected diagnostic")
				return
			}
			if tc.ok {
				names <- name
			}
			body := `"Question":[{"Name":"` + name + `.","Qtype":1,"Qclass":1}],`
			if strings.Contains(tc.fields, "Question") {
				body = ""
			}
			io.WriteString(w, "{"+body+tc.fields+"}")
		})
		if resolverFresh(filepath.Join(c.home, "engine")) != tc.ok {
			t.Fatal(tc.fields)
		}
	}
	if len(names) != 2 || <-names == <-names {
		t.Fatal("reused diagnostic name")
	}
}
