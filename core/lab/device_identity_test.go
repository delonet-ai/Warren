package lab

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"warren/core/state"
)

func TestHardwareIdentityFailsClosedAndDoesNotDependOnWAN(t *testing.T) {
	path := filepath.Join(t.TempDir(), "serial")
	for _, data := range [][]byte{nil, []byte("00000000\x00"), []byte("abc"), []byte("abcd\x00x"), []byte("ab\ncd"), bytes.Repeat([]byte("a"), 257)} {
		if e := os.WriteFile(path, data, 0600); e != nil {
			t.Fatal(e)
		}
		if _, e := hardwareIdentity(path); e == nil {
			t.Fatal("accepted invalid identity")
		}
	}
	if e := os.WriteFile(path, []byte("a1b2c3d4e5f6\x00"), 0600); e != nil {
		t.Fatal(e)
	}
	pin, e := hardwareIdentity(path)
	if e != nil {
		t.Fatal(e)
	}
	b := Binding{DeviceIdentity: pin, WANMAC: "00:00:00:00:00:01", WANInterface: "absent"}
	if e = matchHardware(b, path); e != nil {
		t.Fatal("recovery depended on WAN", e)
	}
	b.WANMAC = "00:00:00:00:00:02"
	if e = matchHardware(b, path); e != nil {
		t.Fatal(e)
	}
	if e = os.WriteFile(path, []byte("different-board"), 0600); e != nil {
		t.Fatal(e)
	}
	if e = matchHardware(b, path); e == nil {
		t.Fatal("accepted another board")
	}
	if e = matchHardware(b, path+"missing"); e == nil {
		t.Fatal("accepted missing serial")
	}
}

func TestDevicePinCASIdentityAndJournalInvariance(t *testing.T) {
	s, in, p, r := persistentFixture(t)
	if _, e := s.Stage(in); e != nil {
		t.Fatal(e)
	}
	path := filepath.Join(p.root, "platform.json")
	original := pretty(p.binding)
	if e := atomicPrivate(path, original); e != nil {
		t.Fatal(e)
	}
	before, _ := s.Status()
	pin := strings.Repeat("a", 64)
	inspect := func(b Binding) (string, error) {
		if b.WANMAC != p.binding.WANMAC || b.Installation != before.Record.Installation {
			t.Fatal("wrong admission binding")
		}
		return pin, nil
	}
	if e := p.pinDevice(s, 0, inspect); e == nil {
		t.Fatal("stale CAS accepted")
	}
	if e := p.pinDevice(s, 1, func(Binding) (string, error) { return "", errors.New("WAN MAC mismatch") }); e == nil {
		t.Fatal("unverified device enrolled")
	}
	unchanged, _ := os.ReadFile(path)
	if !bytes.Equal(unchanged, original) {
		t.Fatal("failed pin wrote binding")
	}
	if e := p.pinDevice(s, 1, inspect); e != nil {
		t.Fatal(e)
	}
	if e := p.pinDevice(s, 1, inspect); e != nil {
		t.Fatal("same pin not idempotent", e)
	}
	after, _ := s.Status()
	if after.Record.Sequence != before.Record.Sequence {
		t.Fatal("pin changed journal")
	}
	pinned, _ := os.ReadFile(path)
	if e := p.pinDevice(s, 1, func(Binding) (string, error) { return strings.Repeat("b", 64), nil }); e == nil {
		t.Fatal("changed board enrolled")
	}
	now, _ := os.ReadFile(path)
	if !bytes.Equal(now, pinned) {
		t.Fatal("pin mismatch changed binding")
	}
	// Pinned recovery must not weaken apply admission.
	p.c.inspect = func(Spec) error { return errors.New("WAN MAC mismatch") }
	if e := p.networkCheck(); e == nil {
		t.Fatal("pinned board bypassed WAN apply check")
	}
	p.c.inspect = func(Spec) error { return nil }
	if e := state.NewCoordinator(s, admittedFake{p}).Apply(1); e != nil {
		t.Fatal(e)
	}
	if e := p.pinDevice(s, 1, inspect); e == nil {
		t.Fatal("enabled pin accepted")
	}
	if r.starts != 1 {
		t.Fatal("unexpected engine transition")
	}
}
