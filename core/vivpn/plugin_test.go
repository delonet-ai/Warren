package vivpn

import (
	"encoding/base32"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestDelayedCodeAndLostResponse(t *testing.T) {
	for _, mode := range []string{"ok", "lost", "stale", "active"} {
		t.Run(mode, func(t *testing.T) {
			dir := t.TempDir()
			os.Chmod(dir, 0700)
			key := []byte("12345678901234567890")
			seed := base32.StdEncoding.EncodeToString(key)
			if code(key, 1) != "287082" {
				t.Fatal("wrong TOTP")
			}
			b, _ := json.Marshal(account{Username: "user", Password: "test only", Seed: seed})
			if configure(dir, b) != nil {
				t.Fatal("configure")
			}
			st, _ := os.Stat(filepath.Join(dir, "account.json"))
			if st.Mode().Perm() != 0600 {
				t.Fatal("permissions")
			}
			const id = "12345678901234567890123456789012"
			starts, submits := 0, 0
			now := time.Unix(61, 0)
			call := func(r request) response {
				switch r.Action {
				case "status":
					if mode == "active" {
						return response{State: "connected"}
					}
					if starts == 0 {
						return response{State: "disconnected"}
					}
					now = now.Add(time.Minute)
					if mode == "stale" {
						return response{State: "otp", Attempt: "foreign"}
					}
					return response{State: "otp", Attempt: id}
				case "start":
					starts++
					if r.Code != "" || r.Password == "" {
						t.Fatal("early code")
					}
					return response{State: "connecting", Attempt: id}
				case "otp":
					submits++
					if r.Password != "" || r.Username != "" || r.Attempt != id || r.Code != code(key, 4) {
						t.Fatal("wrong second factor")
					}
					if mode == "lost" {
						return response{}
					}
					return response{State: "verifying", Attempt: id}
				}
				return response{}
			}
			clock := func() time.Time { return now }
			err := connect(dir, call, clock)
			if (err == nil) != (mode == "ok") {
				t.Fatal(mode)
			}
			if mode == "ok" || mode == "lost" {
				if configure(dir, b) != nil || connect(dir, call, clock) == nil || submits != 1 || starts != 1 {
					t.Fatal("replay")
				}
			} else if submits != 0 || mode == "active" && starts != 0 {
				t.Fatal("unexpected submission")
			}
		})
	}
}
func TestRejectMalformed(t *testing.T) {
	dir := t.TempDir()
	for _, input := range []string{"{}", `{"username":"x","password":"x","seed":"123456"}`, `{"username":"x","password":"x","seed":"AAAAAAAAAAAAAAAA","code":"123456"}`} {
		if configure(dir, []byte(input)) == nil {
			t.Fatal("invalid accepted")
		}
	}
}

func TestRestoreOptInAndSingleAttempt(t *testing.T) {
	dir, run := t.TempDir(), t.TempDir()
	attempts, waits := 0, 0
	login := func() error { attempts++; return errUnavailable }
	pause := func() bool { waits++; return waits < 4 }
	ready := func() bool { return waits >= 2 }
	if restore(dir, run, ready, login, pause) == nil || waits != 0 || attempts != 0 {
		t.Fatal("implicit opt-in")
	}
	if os.Mkdir(filepath.Join(dir, "autostart"), 0700) != nil {
		t.Fatal("enable")
	}
	for i := 0; i < 2; i++ {
		if restore(dir, run, ready, login, pause) == nil {
			t.Fatal("lost response")
		}
	}
	if attempts != 1 || waits != 2 {
		t.Fatal("retry or premature start")
	}
	if err := restore(dir, t.TempDir(), ready, func() error { return nil }, pause); err != nil {
		t.Fatal("next boot")
	}
	if disconnected(response{State: "disconnected", Result: "stop_failed"}) || !disconnected(response{State: "disconnected", Result: "stopped"}) {
		t.Fatal("stop result")
	}
}

func TestPortableAccount(t *testing.T) {
	b, _ := json.Marshal(account{Username: "test", Password: "fixture", Seed: base32.StdEncoding.EncodeToString([]byte("12345678901234567890"))})
	if !ValidAccount(b) || ValidAccount([]byte("{}")) || ValidAccount(append(b, 'x')) {
		t.Fatal("portable account validation")
	}
}
