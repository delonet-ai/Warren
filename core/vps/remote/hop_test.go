package remote

import (
	"encoding/json"
	"os"
	"strings"
	"testing"
	"time"
)

func hopFixture(t *testing.T) hopPlan {
	t.Helper()
	p := hopPlan{ID: randomID(), Owner: randomID(), Port: 38524, Source: "192.0.2.7", EntryIP: "192.0.2.8", ExitIP: "192.0.2.9", Phase: "published"}
	var e error
	for i := range p.Roles {
		p.Roles[i].Client, e = newCredential()
		if e != nil {
			t.Fatal(e)
		}
		p.Roles[i].Link, e = newCredential()
		if e != nil {
			t.Fatal(e)
		}
	}
	p.OriginE, e = newOrigin()
	if e != nil {
		t.Fatal(e)
	}
	p.OriginM, e = newOrigin()
	if e != nil {
		t.Fatal(e)
	}
	p.Assignment = p.assignment()
	return p
}
func TestHopDedicatedRoles(t *testing.T) {
	p := hopFixture(t)
	m := string(p.config(true, p.EntryIP, p.ExitIP))
	e := string(p.config(false, p.ExitIP, p.ExitIP))
	if !json.Valid([]byte(m)) || !json.Valid([]byte(e)) || strings.Contains(m, "freedom") || strings.Contains(m, "aitools") || !strings.Contains(e, "UseIPv4") {
		t.Fatal("wrong routing")
	}
	for _, value := range []string{m, e} {
		if !strings.Contains(value, "127.0.0.1:38526") || strings.Contains(value, hopSNI+":443") || !strings.Contains(value, "blackhole") {
			t.Fatal("unsafe fallback")
		}
	}
	seen := map[string]bool{}
	for i, r := range p.Roles {
		for _, id := range []string{r.Client.UUID, r.Link.UUID} {
			if seen[id] {
				t.Fatal("shared identity")
			}
			seen[id] = true
		}
		if !strings.Contains(m, r.Client.Private) || !strings.Contains(m, r.Link.Public) || strings.Contains(m, r.Link.Private) || !strings.Contains(e, r.Link.Private) || strings.Contains(e, r.Client.UUID) || strings.Contains(p.link(i), r.Client.Private) {
			t.Fatal("leaked credentials")
		}
	}
	p.Persistent = true
	if p.Assignment == p.assignment() {
		t.Fatal("changed lifetime accepted")
	}
	p.Persistent = false
	p.Roles[0], p.Roles[1] = p.Roles[1], p.Roles[0]
	if p.assignment() == p.Assignment {
		t.Fatal("swapped roles accepted")
	}
}
func TestHopRoleProofAndJournal(t *testing.T) {
	p := hopFixture(t)
	r := hopObservation{State: "running", Ports: []int{p.Port}}
	other := hopObservation{State: "running", Ports: []int{p.Port + 1}}
	if checkRole(p.Port, 0, r, r) != nil || checkRole(p.Port, 0, r, other) == nil || checkRole(p.Port, 0, other, r) == nil {
		t.Fatal("mixed role")
	}
	both := hopObservation{State: "running", Ports: []int{p.Port, p.Port + 1}}
	if checkRole(p.Port, 0, both, both) == nil {
		t.Fatal("ambiguous role accepted")
	}
	if checkRole(p.Port, 0, r, both) != nil || checkRole(p.Port, 1, other, both) != nil ||
		checkRole(p.Port, 1, other, r) == nil || checkRole(p.Port, 1, both, other) == nil {
		t.Fatal("lingering exit association must not replace the requested role")
	}
	both.Ports[1]++
	if checkRole(p.Port, 0, r, both) == nil {
		t.Fatal("unrelated listener accepted")
	}
	p.Verified = time.Now().Unix() - 31
	if p.fresh() {
		t.Fatal("stale admission")
	}
	p.Verified = time.Now().Unix() + 60
	if p.fresh() {
		t.Fatal("future admission")
	}
	h := hopController{p: p, home: t.TempDir()}
	h.m.dst.Address = p.EntryIP
	h.e.dst.Address = p.ExitIP
	if h.save("sender") != nil || h.load(p.ID) != nil || h.p.Phase != "sender" {
		t.Fatal("lost checkpoint")
	}
	h.e.binding = "drift"
	if h.load(p.ID) != errStale {
		t.Fatal("accepted changed binding")
	}
	for file, pin := range map[string]string{"warren-hop.py": hopHelper, "warren-hop.service": hopUnit} {
		data, e := os.ReadFile("../../../payload/" + file)
		if e != nil || digest(data) != pin {
			t.Fatal(file)
		}
	}
}
