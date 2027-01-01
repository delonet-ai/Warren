package remote

import (
	"encoding/json"
	"os"
	"strings"
	"testing"
)

// Run only inside the isolated adapter fixture. No test helper ever writes
// to host configuration or communicates with a real account.
func TestModuleFixture(t *testing.T) {
	if os.Getenv("WARREN_MODULE_FIXTURE") != "1" {
		t.Skip("isolated module fixture only")
	}
	if b, _ := os.ReadFile("/tmp/warren-module-fixture"); string(b) != "fixture\n" {
		t.Fatal("fixture missing")
	}
	run := func(op string) {
		a := Action{Op: op, Sequence: 1}
		if _, e := moduleBinding(a); e != nil {
			t.Fatal(op, e)
		}
		if e := applyModule(a); e != nil {
			t.Fatal(op, e)
		}
	}
	run("vpn-up")
	if _, e := moduleBinding(Action{Op: "vpn-up", Sequence: 1}); e == nil {
		t.Fatal("duplicate connection")
	}
	run("vpn-down")
	run("remote-start")
	run("poll")
	run("remote-stop")
	run("bot-restart")
	data, _ := json.Marshal(moduleStatus())
	if strings.Contains(string(data), "SECRET") || strings.Contains(string(data), "PRIVATE") {
		t.Fatal("module detail escaped")
	}
	calls, _ := os.ReadFile("/tmp/actions")
	if string(calls) != "up\ndown\nstart\npoll\nstop\nrestart\n" {
		t.Fatal("commands are not single-shot")
	}
}
