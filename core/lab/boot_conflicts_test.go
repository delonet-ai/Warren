package lab

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"warren/core/routing"
	"warren/core/state"
)

type ownedSnapshot struct {
	Data string
	Mode os.FileMode
	Link string
}

func snapshotOwned(t *testing.T, p *PersistentBackend) map[string]ownedSnapshot {
	t.Helper()
	result := map[string]ownedSnapshot{}
	for _, resource := range []string{"/etc/sysctl.conf", firewallInit, bootInclude} {
		path := p.system(resource)
		info, e := os.Lstat(path)
		if e != nil {
			t.Fatal(e)
		}
		data, e := os.ReadFile(path)
		if e != nil {
			t.Fatal(e)
		}
		link, _ := os.Readlink(path)
		result[resource] = ownedSnapshot{string(data), info.Mode(), link}
	}
	return result
}

func TestRecoveryPreservesConflictingOwnedFiles(t *testing.T) {
	for _, resource := range []string{"/etc/sysctl.conf", firewallInit, bootInclude} {
		for _, kind := range []string{"content", "mode", "symlink"} {
			t.Run(filepath.Base(resource)+"/"+kind, func(t *testing.T) {
				s, p, r, _ := bootFixture(t)
				if e := p.EnableBoot(s, 1); e != nil {
					t.Fatal(e)
				}
				path := p.system(resource)
				switch kind {
				case "content":
					f, e := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0)
					if e != nil {
						t.Fatal(e)
					}
					_, e = f.WriteString("# FAKE_PRIVATE_ADMIN_VALUE\n")
					f.Close()
					if e != nil {
						t.Fatal(e)
					}
				case "mode":
					mode := os.FileMode(0600)
					if resource == firewallInit {
						mode = 0700
					}
					if resource == bootInclude {
						mode = 0400
					}
					if e := os.Chmod(path, mode); e != nil {
						t.Fatal(e)
					}
				case "symlink":
					if e := os.Rename(path, path+".administrator-copy"); e != nil {
						t.Fatal(e)
					}
					if e := os.Symlink(path+".administrator-copy", path); e != nil {
						t.Fatal(e)
					}
				}
				before := snapshotOwned(t, p)
				status, e := p.RuntimeStatus(s)
				if e != nil {
					t.Fatal(e)
				}
				fields := status.(map[string]any)
				if fields["boot_protection_valid"] != false {
					t.Fatal("drift reported as valid protection")
				}
				issues := fields["boot_conflicts"].([]bootConflict)
				want := "metadata-drift"
				if kind == "content" {
					want = "content-drift"
				}
				if len(issues) != 1 || issues[0].Resource != resource || issues[0].Reason != want {
					t.Fatal("conflict not attributed to actual resource", issues)
				}
				encoded, _ := json.Marshal(status)
				if bytes.Contains(encoded, []byte("FAKE_PRIVATE_ADMIN_VALUE")) {
					t.Fatal("configuration contents leaked through status")
				}
				if e = state.NewCoordinator(s, admittedFake{p}).Recover(1); e == nil || routing.ExitCode(e) != 5 {
					t.Fatal("conflicting recovery falsely succeeded", e)
				}
				for name, after := range snapshotOwned(t, p) {
					if after != before[name] {
						t.Fatal("recovery changed a conflicting or unrelated owned file", name)
					}
				}
				ss, e := s.Status()
				if e != nil {
					t.Fatal(e)
				}
				if ss.Record.Pending == nil || ss.Record.Pending.Kind != "recover" || !ss.Record.Enabled || !r.table || r.capture {
					t.Fatal("blocked recovery lost intent or protection")
				}
			})
		}
	}
}

func TestPreparingPreflightsAllOwnedFilesBeforeWrites(t *testing.T) {
	s, p, _, _ := bootFixture(t)
	if e := p.EnableBoot(s, 1); e != nil {
		t.Fatal(e)
	}
	boot, e := p.readBoot()
	if e != nil {
		t.Fatal(e)
	}
	boot.Phase = "preparing"
	if e = p.saveBoot(boot); e != nil {
		t.Fatal(e)
	}
	// A resumable sysctl step must not be replayed when a different owned
	// resource has acquired an administrator edit in the meantime.
	if e = os.WriteFile(p.system("/etc/sysctl.conf"), []byte(boot.Before), 0644); e != nil {
		t.Fatal(e)
	}
	f, e := os.OpenFile(p.system(firewallInit), os.O_APPEND|os.O_WRONLY, 0)
	if e != nil {
		t.Fatal(e)
	}
	_, e = f.WriteString("# Later administrator edit\n")
	f.Close()
	if e != nil {
		t.Fatal(e)
	}
	before := snapshotOwned(t, p)
	if e = p.EnableBoot(s, 1); e == nil || routing.ExitCode(e) != 3 {
		t.Fatal("preparing replay ignored unrelated conflict", e)
	}
	for name, after := range snapshotOwned(t, p) {
		if after != before[name] {
			t.Fatal("preparing replay changed file before complete preflight", name)
		}
	}
}

func TestRecoveryPreservesUnownedDNSForwarding(t *testing.T) {
	s, p, r, _ := bootFixture(t)
	dhcp := p.system("/etc/config/dhcp")
	if e := os.MkdirAll(filepath.Dir(dhcp), 0755); e != nil {
		t.Fatal(e)
	}
	before := []byte("config dnsmasq\n list server '/fixture.invalid/192.0.2.53'\n")
	if e := os.WriteFile(dhcp, before, 0600); e != nil {
		t.Fatal(e)
	}
	if e := p.EnableBoot(s, 1); e != nil {
		t.Fatal(e)
	}
	changed := append(append([]byte{}, before...), []byte(" list server '/later.invalid/192.0.2.54'\n")...)
	if e := os.WriteFile(dhcp, changed, 0600); e != nil {
		t.Fatal(e)
	}
	status, e := p.RuntimeStatus(s)
	if e != nil {
		t.Fatal(e)
	}
	scope := status.(map[string]any)["dns_scope"].(map[string]any)
	if scope["system_dnsmasq_owned"] != false || scope["mode"] != "managed-ingress-dnat" {
		t.Fatal("unowned DNS forwarding presented as managed")
	}
	if e = state.NewCoordinator(s, admittedFake{p}).Recover(1); e != nil {
		t.Fatal(e)
	}
	after, e := os.ReadFile(dhcp)
	if e != nil || !bytes.Equal(after, changed) {
		t.Fatal("recover overwrote later DNS forwarding")
	}
	if r.capture || r.table {
		t.Fatal("explicit recover left protection active")
	}
	for _, cmd := range r.calls {
		if strings.Contains(cmd, "uci set") || strings.Contains(cmd, "uci commit") {
			t.Fatal("DNS fixture caused implicit UCI writes")
		}
	}
}

func TestPreparingPreservesModifiedPrivateGuard(t *testing.T) {
	s, p, _, _ := bootFixture(t)
	if e := p.EnableBoot(s, 1); e != nil {
		t.Fatal(e)
	}
	boot, e := p.readBoot()
	if e != nil {
		t.Fatal(e)
	}
	boot.Phase = "preparing"
	if e = p.saveBoot(boot); e != nil {
		t.Fatal(e)
	}
	foreign := []byte("# administrator guard edit\n")
	if e = os.WriteFile(p.bootPath("guard.nft"), foreign, 0600); e != nil {
		t.Fatal(e)
	}
	before := snapshotOwned(t, p)
	if e = p.EnableBoot(s, 1); e == nil {
		t.Fatal("preparing overwrote guard drift")
	}
	current, _ := os.ReadFile(p.bootPath("guard.nft"))
	if !bytes.Equal(current, foreign) {
		t.Fatal("private guard edit lost")
	}
	for name, after := range snapshotOwned(t, p) {
		if after != before[name] {
			t.Fatal("preparing changed another owned file", name)
		}
	}
}

func TestInterruptedRecoveryAndDamagedPrivateGuardRemainRecoverable(t *testing.T) {
	s, p, r, _ := bootFixture(t)
	if e := p.EnableBoot(s, 1); e != nil {
		t.Fatal(e)
	}
	boot, e := p.readBoot()
	if e != nil {
		t.Fatal(e)
	}
	// Simulate completed early steps of a prior recovery; no new edit exists.
	if e = os.WriteFile(p.system("/etc/sysctl.conf"), []byte(boot.Before), 0644); e != nil {
		t.Fatal(e)
	}
	if e = os.Remove(p.system(bootInclude)); e != nil {
		t.Fatal(e)
	}
	if e = os.WriteFile(p.bootPath("guard.nft"), []byte("damaged cache of boot rules"), 0600); e != nil {
		t.Fatal(e)
	}
	if e = state.NewCoordinator(s, admittedFake{p}).Recover(1); e != nil {
		t.Fatal("explicit recovery could not finish", e)
	}
	ss, e := s.Status()
	if e != nil {
		t.Fatal(e)
	}
	if ss.Record.Enabled || ss.Record.Pending != nil || r.table {
		t.Fatal("interrupted recovery was not completed")
	}
	current, _ := os.ReadFile(p.system(firewallInit))
	if string(current) != boot.FirewallBefore {
		t.Fatal("firewall original not restored")
	}
}
