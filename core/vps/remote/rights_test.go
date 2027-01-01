package remote

import (
	"context"
	"encoding/json"
	"errors"
	"net/netip"
	"os"
	"path/filepath"
	"testing"
	"warren/core/recovery"
)

func TestClientDNSAfterCutover(t *testing.T) {
	p := hopPlan{Phase: "active", Client: "second", Host: "m.example.test", EntryIP: "192.0.2.23"}
	for _, answers := range [][]string{nil, {"192.0.2.19"}, {"192.0.2.23", "192.0.2.19"}, {"192.0.2.23", "2001:db8::1"}, {"192.0.2.23"}} {
		e := checkClientAddress(p, func(ctx context.Context, network, host string) ([]netip.Addr, error) {
			if host != p.Host+"." || network != "ip" {
				t.Fatal("lookup scope")
			}
			var ips []netip.Addr
			for _, s := range answers {
				ips = append(ips, netip.MustParseAddr(s))
			}
			return ips, nil
		})
		if (e == nil) != (len(answers) == 1 && answers[0] == p.EntryIP) {
			t.Fatal(answers, e)
		}
	}
	p.Host = p.EntryIP
	if checkClientAddress(p, nil) != nil {
		t.Fatal("numeric address")
	}
	p.Phase = "revoked"
	if checkClientAddress(p, nil) == nil {
		t.Fatal("revoked")
	}
}
func TestRightsGapAndStaleGrant(t *testing.T) {
	v := recovery.Vault{Dir: t.TempDir(), Key: recovery.NewKey()}
	id := randomID()
	b, _ := json.Marshal([]string{id})
	name, e := v.Save("rights", b)
	if e != nil {
		t.Fatal(e)
	}
	if _, e = v.Save("rights", []byte("[]")); e != nil {
		t.Fatal(e)
	}
	names, _ := v.List("rights")
	if requireHistory(v, names) != nil {
		t.Fatal("complete")
	}
	p := hopPlan{Client: "second", ID: id, Phase: "active"}
	im := NetworkImage{Pairs: map[string]PairImage{"demo": {Files: map[string][]byte{}}}}
	put := func() { raw, _ := json.Marshal(p); im.Pairs["demo"].Files[p.filename()] = raw }
	put()
	denied, _ := revokedIDs(v)
	if !errors.Is(checkClients(im, denied), errRevoked) {
		t.Fatal("stale grant")
	}
	p.Phase = "revoked"
	put()
	if e := checkClients(im, denied); e != nil {
		t.Fatal(e)
	}
	if os.Remove(filepath.Join(v.Dir, name)) != nil || !errors.Is(requireHistory(v, names), errHistory) {
		t.Fatal("gap")
	}
	if checkClients(im, nil) != errHistory {
		t.Fatal("missing revocation")
	}
}
