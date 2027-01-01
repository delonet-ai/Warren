package remote

import (
	"bytes"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"warren/core/lab"
	"warren/core/recovery"
)

func TestClosedSnapshot(t *testing.T) {
	v := recovery.Vault{Dir: t.TempDir(), Key: recovery.NewKey()}
	router := RouterImage{Version: 1, Profile: json.RawMessage(`{"fixture":"private"}`), Modules: map[string][]byte{"awg/server.json": []byte("secret")}}
	r, e := commitSnapshot(v, router, NetworkImage{}, Snapshot{})
	if e != nil {
		t.Fatal(e)
	}
	x, _, _, e := readSnapshot(v, r.Name)
	if e != nil || !bytes.Equal(x.Profile, router.Profile) {
		t.Fatal("incomplete snapshot")
	}
	router.Modules["../unauthorized"] = []byte("x")
	r, e = commitSnapshot(v, router, NetworkImage{}, Snapshot{})
	if e != nil {
		t.Fatal(e)
	}
	if _, _, _, e = readSnapshot(v, r.Name); e == nil {
		t.Fatal("unsafe module")
	}
	for _, n := range []string{"de-1", "vps-de1", "vps-de-1", "../entry"} {
		if eligibleNode(n) {
			t.Fatal("excluded node")
		}
	}
	if !eligibleNode("berlin") {
		t.Fatal("eligible")
	}
}
func TestClientRotationGuard(t *testing.T) {
	h := &hopController{m: transport{dst: target{Address: "203.0.113.11"}}, e: transport{dst: target{Address: "203.0.113.22"}}}
	c := BackupRequest{Client: "client-one", Host: "home.example.test", Port: 38123}
	p, err := clientPlan(h, c)
	if err != nil {
		t.Fatal(err)
	}
	p.Source = "203.0.113.55"
	p.Phase = "active"
	p.Assignment = p.assignment()
	old := p.clientLink()
	if !strings.Contains(old, "home.example.test:38123") || strings.Contains(old, p.Roles[1].Client.UUID) || p.Reverse != nil {
		t.Fatal("client separation")
	}
	m := string(p.config(true, p.EntryIP, p.ExitIP))
	if strings.Count(m, p.Source+"/32") != 1 || strings.Contains(m, "freedom") {
		t.Fatal("dynamic client opened control")
	}
	if strings.Count(string(p.config(false, p.ExitIP, p.ExitIP)), p.EntryIP+"/32") < 2 {
		t.Fatal("exit open")
	}
	raw, _ := json.Marshal(p)
	if _, e := decodePlan(h, p.filename(), raw); e != nil {
		t.Fatal(e)
	}
	p.ClientSource = "203.0.113.56"
	if p.matchesAssignment() {
		t.Fatal("drift")
	}
	p.EntryIP = "203.0.113.33"
	if p.clientLink() != old {
		t.Fatal("migration changed vless")
	}
	p.Phase = "revoked"
	if p.clientLink() != "" {
		t.Fatal("issued revoked link")
	}
}
func TestInterruptedSwap(t *testing.T) {
	for stage := 0; stage < 3; stage++ {
		dir := t.TempDir()
		j := cutover{Pair: "pair", Stage: randomID(), Old: randomID()}
		name := filepath.Join(dir, j.Pair)
		tmp := filepath.Join(dir, ".move-"+j.Stage)
		os.Mkdir(name, 0700)
		os.Mkdir(tmp, 0700)
		os.WriteFile(filepath.Join(tmp, "ok"), []byte("1"), 0600)
		if stage >= 1 {
			os.Rename(name, filepath.Join(dir, ".previous-"+j.Old))
		}
		if stage == 2 {
			os.Rename(tmp, name)
		}
		if finishMove(dir, j) != nil || finishMove(dir, j) != nil || !private(filepath.Join(name, "ok"), false) {
			t.Fatal("resume", stage)
		}
	}
}

func testHost(octet byte) (string, string) {
	key := append([]byte("\x00\x00\x00\x0bssh-ed25519\x00\x00\x00\x20"), bytes.Repeat([]byte{octet}, 32)...)
	hash := sha256.Sum256(key)
	return base64.StdEncoding.EncodeToString(key), "SHA256:" + base64.RawStdEncoding.EncodeToString(hash[:])
}
func demoPair(t *testing.T, home string) *hopController {
	t.Helper()
	for i, side := range []string{"entry", "exit"} {
		dir := filepath.Join(home, side)
		if os.Mkdir(dir, 0700) != nil {
			t.Fatal("pair home")
		}
		key, pin := testHost(byte(i))
		ip := []string{"192.0.2.10", "192.0.2.20"}[i]
		b, _ := json.Marshal(target{Node: side, Address: ip, Pin: pin, Managed: true})
		for key, b := range map[string][]byte{"target.json": b, "identity": []byte("test-ssh"), ".ssh/known_hosts": []byte(ip + " ssh-ed25519 " + key + "\n")} {
			if e := safeWrite(dir, key, b); e != nil {
				t.Fatal(e)
			}
		}
		for _, file := range []string{"warren-vps.py", "warren-xray.service", "warren-hop.service", "warren-hop.py", "warren-recovery.py"} {
			raw, e := os.ReadFile("../../../payload/" + file)
			if e != nil || safeWrite(dir, file, raw) != nil {
				t.Fatal("payload")
			}
		}
	}
	h, e := controllers(home)
	if e != nil {
		t.Fatal(e)
	}
	h.p = hopFixture(t)
	p := &h.p
	p.EntryIP = h.m.dst.Address
	p.ExitIP = h.e.dst.Address
	p.EntryBinding = h.m.binding
	p.ExitBinding = h.e.binding
	p.Persistent = true
	p.Reverse = &hopRole{}
	p.Reverse.Client, _ = newCredential()
	p.Reverse.Link, _ = newCredential()
	p.Assignment = p.assignment()
	if e = h.save("active"); e != nil {
		t.Fatal(e)
	}
	return h
}
func TestRestoreNASAndChangeMoscow(t *testing.T) {
	source := t.TempDir()
	h := demoPair(t, source)
	client, e := clientPlan(h, BackupRequest{Client: "second-house", Host: "vps.example.test", Port: 40000})
	if e != nil {
		t.Fatal(e)
	}
	client.Source = h.p.Source
	client.Assignment = client.assignment()
	h.p = client
	if e = h.save("active"); e != nil {
		t.Fatal(e)
	}
	report := Snapshot{}
	pair, e := capturePair(source, &report, false)
	if e != nil || report.Clients != 1 {
		t.Fatal("capture", e)
	}
	v := recovery.Vault{Dir: t.TempDir(), Key: recovery.NewKey()}
	asset := []byte("fake-zip-for-test-only")
	prev := archives["x86_64"]
	archives["x86_64"] = digest(asset)
	defer func() { archives["x86_64"] = prev }()
	assetName, e := v.Save("asset", asset)
	if e != nil {
		t.Fatal(e)
	}
	rep, e := commitSnapshot(v, RouterImage{Version: 1, Profile: json.RawMessage(`{"fake":true}`)}, NetworkImage{Version: 1, Pairs: map[string]PairImage{"berlin": pair}, Asset: assetName}, report)
	if e != nil {
		t.Fatal(e)
	}
	_, net, zip, e := readSnapshot(v, rep.Name)
	if e != nil {
		t.Fatal(e)
	}
	parent := t.TempDir()
	if e = stagePairs(parent, net, zip); e != nil {
		t.Fatal(e)
	}
	calls := 0
	if attestClients(parent, net, func(h *hopController) error { calls++; return errSSH }) != errRevoked || calls != 1 {
		t.Fatal("missing live witness")
	}
	if attestClients(parent, net, func(h *hopController) error {
		if h.p.ID != client.ID {
			t.Fatal("wrong client")
		}
		return nil
	}) != nil {
		t.Fatal("valid witness")
	}
	key, pin := testHost(3)
	c := BackupRequest{Pair: "berlin", IP: "192.0.2.42", Public: key, Pin: pin}
	paths, edits, e := prepareMove(source, filepath.Join(parent, c.Pair), c, map[string]bool{})
	if e != nil || len(paths) != 2 || len(edits) != 2 {
		t.Fatal("move", e)
	}
	for _, p := range paths {
		if p.old.p.EntryIP == p.next.p.EntryIP || p.old.p.ExitIP != p.next.p.ExitIP || !p.next.p.matchesAssignment() || p.old.p.Roles != p.next.p.Roles || p.old.p.clientLink() != p.next.p.clientLink() {
			t.Fatal("unexpected change")
		}
		oldJSON := p.old.p.config(false, p.old.p.ExitIP, p.old.p.ExitIP)
		newJSON := p.next.p.config(false, p.next.p.ExitIP, p.next.p.ExitIP)
		if bytes.Contains(newJSON, []byte(p.old.p.EntryIP)) || !bytes.Contains(newJSON, []byte(c.IP)) || bytes.Equal(newJSON, oldJSON) {
			t.Fatal("stale address on E")
		}
	}
	bad := t.TempDir()
	if e = stagePairs(bad, net, zip); e != nil {
		t.Fatal(e)
	}
	wrong := c
	wrong.Pin = "SHA256:invalid"
	if _, _, e = prepareMove(source, filepath.Join(bad, c.Pair), wrong, nil); e == nil {
		t.Fatal("untrusted host")
	}
	blocked := t.TempDir()
	if e = stagePairs(blocked, net, zip); e != nil {
		t.Fatal(e)
	}
	ids, _ := json.Marshal([]string{client.ID})
	if _, e = v.Save("rights", ids); e != nil {
		t.Fatal(e)
	}
	denied, e := revokedIDs(v)
	if e != nil {
		t.Fatal(e)
	}
	if _, _, _, err := readSnapshot(v, rep.Name); err != errRevoked {
		t.Fatal("old image accepted", err)
	}
	moves, _, e := prepareMove(source, filepath.Join(blocked, c.Pair), c, denied)
	if e != nil || len(moves) != 1 || moves[0].next.p.Client != "" {
		t.Fatal("revoked client restored", e)
	}
	os.Remove(filepath.Join(v.Dir, rep.Infra))
	if _, _, _, e = readSnapshot(v, rep.Name); e == nil {
		t.Fatal("partial copy accepted")
	}
}

func TestShareRefusesUnrelatedRecoveryKey(t *testing.T) {
	v := recovery.Vault{Dir: t.TempDir(), Key: recovery.NewKey()}
	if e := testShare(v); e != nil {
		t.Fatal(e)
	}
	if _, e := v.Save("router", []byte("test")); e != nil {
		t.Fatal(e)
	}
	before, _ := os.ReadDir(v.Dir)
	wrong := v
	wrong.Key = recovery.NewKey()
	if testShare(wrong) == nil {
		t.Fatal("accepted unrelated key")
	}
	after, _ := os.ReadDir(v.Dir)
	if len(after) != len(before) {
		t.Fatal("changed old folder")
	}
	if e := testShare(v); e != nil {
		t.Fatal(e)
	}
}
func TestBackupInputs(t *testing.T) {
	for _, bad := range []BackupRequest{
		{Op: "client", Pair: "de-1", Client: "test", Port: 35000},
		{Op: "restore", Name: "../router-20261227T000000Z-123456789abcdef0.wrn"},
		{Op: "replace", Pair: "pair", Name: "router-20261227T000000Z-123456789abcdef0.wrn", IP: "192.0.2.1", Pin: "pin", Public: "key"},
		{Op: "configure", Share: &recovery.Share{Host: "192.168.0.4", Folder: "copy", User: "test", Password: "a,nosuid", Key: recovery.NewKey()}},
		{Op: "link", Pair: "../../etc", ID: randomID()},
	} {
		if bad.valid() {
			t.Fatal("invalid operation")
		}
	}
}

func TestBackupCompletion(t *testing.T) {
	for _, cause := range []error{errRole, errHopSSH, errHost, lab.ErrHopProbe, lab.ErrHopDomain, errors.New("unexpected")} {
		var job backupResult
		job.finish(fmt.Errorf("private context: %w", cause))
		if job.State != "failed" || strings.Contains(job.Message, "private") || strings.Contains(job.Message, "unexpected") || (cause.Error() != "unexpected" && job.Message != cause.Error()) {
			t.Fatal("unsafe or missing diagnosis")
		}
	}
	for _, s := range []string{"running", "partial"} {
		j := backupResult{State: s}
		j.finish(nil)
		if (s == "running" && j.State != "done") || (s == "partial" && j.State != "partial") {
			t.Fatal("wrong result", j.State)
		}
		j.finish(errCopy)
		if j.State != "failed" || j.Message == "" {
			t.Fatal("unreported error")
		}
	}
}
