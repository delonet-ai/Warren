package directory

import (
	"context"
	"crypto/tls"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func privateDir(t *testing.T) string {
	t.Helper()
	p := t.TempDir()
	if os.Chmod(p, 0700) != nil {
		t.Fatal("private")
	}
	return p
}
func TestPersonalCatalog(t *testing.T) {
	s := Store{privateDir(t)}
	srv, e := s.Server("192.0.2.11")
	if e != nil {
		t.Fatal(e)
	}
	ln, e := net.Listen("tcp4", "127.0.0.1:0")
	if e != nil {
		t.Fatal(e)
	}
	defer srv.Close()
	go srv.Serve(tls.NewListener(ln, srv.TLSConfig))
	dial := func(ctx context.Context, _, _ string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, "tcp4", ln.Addr().String())
	}
	issue := Admin{"issue", strings.Repeat("a", 32), []Endpoint{{"home", "vless://test@192.0.2.11:443?security=reality", "192.0.2.12"}}}
	now := time.Now()
	code, e := s.Manage(issue, now)
	if e != nil {
		t.Fatal(e)
	}
	old, _ := os.ReadFile(filepath.Join(s.Root, issue.ID+".json"))
	if _, e = s.Manage(issue, now); e == nil {
		t.Fatal("double issue")
	}
	winners := make(chan string, 2)
	for range 2 {
		dir := privateDir(t)
		go func() {
			if _, e := fetch(t.Context(), dir, code, dial); e != nil {
				dir = ""
			}
			winners <- dir
		}()
	}
	a, b := <-winners, <-winners
	if (a == "") == (b == "") {
		t.Fatal("expected one winner")
	}
	if a == "" {
		a = b
	}
	got, e := fetch(t.Context(), a, code, dial)
	if e != nil || got.Revision != 1 {
		t.Fatal("lost response", e)
	}
	issue.Action = "update"
	issue.Exits[0].Exit = "192.0.2.15"
	if _, e = s.Manage(issue, now); e != nil {
		t.Fatal(e)
	}
	got, e = fetch(t.Context(), a, code, dial)
	if e != nil || got.Revision != 2 || got.Exits[0].Exit != "192.0.2.15" {
		t.Fatal("refresh")
	}
	other := issue
	other.Action = "issue"
	other.ID = strings.Repeat("b", 32)
	otherCode, e := s.Manage(other, now)
	if e != nil {
		t.Fatal(e)
	}
	issue.Action = "withdraw"
	if _, e = s.Manage(issue, now); e != nil {
		t.Fatal(e)
	}
	if _, e = fetch(t.Context(), a, code, dial); e == nil {
		t.Fatal("revoked")
	}
	if _, e = fetch(t.Context(), privateDir(t), otherCode, dial); e != nil {
		t.Fatal("unrelated", e)
	}
	if write(s.Root, issue.ID+".json", old) != nil {
		t.Fatal("fixture")
	}
	if _, e = fetch(t.Context(), privateDir(t), code, dial); e == nil {
		t.Fatal("old registry")
	}
}
func TestExpiredAndCancelled(t *testing.T) {
	s := Store{privateDir(t)}
	if _, e := s.Server("192.0.2.1"); e != nil {
		t.Fatal(e)
	}
	now := time.Now()
	a := Admin{"issue", strings.Repeat("f", 32), []Endpoint{{"x", "vless://test@192.0.2.1:443?security=reality", "192.0.2.2"}}}
	code, e := s.Manage(a, now)
	if e != nil {
		t.Fatal(e)
	}
	ticket, e := ticketFrom(code)
	if e != nil {
		t.Fatal(e)
	}
	if _, e = s.claim(a.ID, "device", ticket.Secret, now.Add(15*time.Minute)); e == nil {
		t.Fatal("expired")
	}
	a.Action = "withdraw"
	if _, e = s.Manage(a, now); e != nil {
		t.Fatal(e)
	}
	if _, e = s.claim(a.ID, "device", ticket.Secret, now); e == nil {
		t.Fatal("cancelled")
	}
}
