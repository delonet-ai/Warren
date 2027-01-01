package maintenance

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func releaseFixture(t *testing.T) (Device, []byte, getter) {
	d, _ := fixture(t)
	pub, key, _ := ed25519.GenerateKey(rand.Reader)
	engine := []byte("engine")
	path := d.path("/etc/warren/routing-generations/objects/" + digest(engine) + "/mihomo")
	if e := os.MkdirAll(filepath.Dir(path), 0700); e != nil {
		t.Fatal(e)
	}
	for p, b := range map[string][]byte{path: engine, d.path("engine.sha256"): []byte(digest(engine)), d.path(home + "/public"): pub} {
		if e := os.WriteFile(p, b, 0600); e != nil {
			t.Fatal(e)
		}
	}
	data, e := Build(d.root, 2, "w2-beta-20261231-01", 2026123101, key.Seed())
	if e != nil {
		t.Fatal(e)
	}
	return d, data, func(ctx context.Context, u string, n int64) ([]byte, error) {
		if u == releasesURL {
			return fmt.Appendf(nil, `[{"tag_name":"w2-20261231-02","draft":true},{"tag_name":"w2-beta-20261231-01","body":"Notes","prerelease":true,"assets":[{"name":"warren2.wup","state":"uploaded","size":%d,"browser_download_url":"http://localhost/"}]}]`, len(data)), nil
		}
		if u != assetBase+"w2-beta-20261231-01/warren2.wup" || n != int64(len(data)) {
			t.Fatal("unexpected asset", u)
		}
		return data, nil
	}
}
func TestReleaseLifecycle(t *testing.T) {
	for _, mode := range []string{"confirm", "lost session", "reboot", "partial", "tamper", "backup failure", "interrupted", "engine", "same number"} {
		t.Run(mode, func(t *testing.T) {
			d, data, get := releaseFixture(t)
			if !d.Run("stable", "").OK || d.Run("beta", "").OK {
				t.Fatal("queue")
			}
			d.process(get, nil, nil)
			if d.job().Phase != "empty" {
				t.Fatal("beta as stable")
			}
			if mode == "partial" {
				base := get
				get = func(ctx context.Context, url string, n int64) ([]byte, error) {
					if url != releasesURL {
						return data[:100], nil
					}
					return base(ctx, url, n)
				}
			}
			if mode == "tamper" {
				data[92] ^= 1
			}
			if mode == "engine" {
				os.Remove(d.path("/etc/warren/routing-generations/objects/" + digest([]byte("engine")) + "/mihomo"))
			}
			if mode == "same number" {
				if d.save(state{Number: 2026123101}) != nil {
					t.Fatal("setup")
				}
			}
			if !d.Run("beta", "").OK {
				t.Fatal("beta")
			}
			d.process(get, nil, nil)
			j := d.job()
			switch mode {
			case "same number":
				if j.Phase != "current" {
					t.Fatal(j)
				}
				return
			case "partial", "tamper", "engine":
				if j.Phase != "failed" || d.Run("upgrade", digest(data)).OK {
					t.Fatal(j)
				}
				return
			}
			if j.Phase != "ready" || d.Run("upgrade", "wrong").OK || !d.Run("upgrade", j.Hash).OK {
				t.Fatal(j)
			}
			if mode == "interrupted" {
				j.Phase = "installing"
				d.saveJob(j)
			}
			copied := false
			d.process(nil, func() (string, error) {
				if d.Run("beta", "").OK {
					t.Fatal("overlap")
				}
				if mode == "backup failure" {
					return "", bad
				}
				copied = true
				return "copy", nil
			}, func(hash string) Result {
				if !copied {
					t.Fatal("no backup")
				}
				return d.Run("install-release", hash)
			})
			s := d.Run("status", "")
			if mode == "backup failure" || mode == "interrupted" {
				if s.Trial != "" || d.job().Phase != "failed" {
					t.Fatal(s)
				}
				return
			}
			if !s.OK || s.Trial == "" || s.Seconds != 300 || s.Hash != digest(data) {
				t.Fatal(s)
			}
			if mode == "confirm" {
				if !d.Run("confirm", s.Hash).OK {
					t.Fatal("confirm")
				}
			} else if mode == "reboot" {
				d.boot = "new"
			} else {
				d.now += 301
			}
			s = d.Run("status", "")
			if s.Trial != "" || (s.Number > 0) != (mode == "confirm") {
				t.Fatal(s)
			}
		})
	}
}
func TestGitHubRedirectScope(t *testing.T) {
	for _, u := range []string{"http://github.com/test", "https://github.com.attacker.invalid/", "https://localhost/", "https://user@github.com/", "https://github.com:444/"} {
		req, _ := http.NewRequest("GET", u, nil)
		if allowedDownload(req, nil) == nil {
			t.Fatal(u)
		}
	}
	req, _ := http.NewRequest("GET", "https://release-assets.githubusercontent.com/a", nil)
	if allowedDownload(req, nil) != nil {
		t.Fatal("asset")
	}
}

func TestOfflineQueueAndConfirmedVersion(t *testing.T) {
	d, data := fixture(t)
	if d.Run("upgrade-file", "stale").OK || !d.Run("upgrade-file", digest(data)).OK {
		t.Fatal("file binding")
	}
	if _, e := os.Stat(d.path(upload)); !os.IsNotExist(e) {
		t.Fatal("duplicate file")
	}
	d.process(nil, func() (string, error) { return "copy", nil }, func(h string) Result { return d.Run("install-release", h) })
	if !d.Run("confirm", digest(data)).OK || d.Run("status", "").Release.Phase != "confirmed" {
		t.Fatal("confirmation")
	}
}

// Exercise real HTTPS and release redirects against a private test CA.
// No test mirror, hostname override or extra CA is shipped on the router.
func TestReleaseHTTPS(t *testing.T) {
	d, packet, _ := releaseFixture(t)
	tag := "w2-beta-20261231-01"
	srv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.Host {
		case "api.github.com":
			fmt.Fprintf(w, `[{"tag_name":%q,"prerelease":true,"assets":[{"name":"warren2.wup","size":%d,"state":"uploaded"}]}]`, tag, len(packet))
		case "github.com":
			if !strings.HasSuffix(r.URL.Path, "/"+tag+"/warren2.wup") {
				t.Error("path")
			}
			http.Redirect(w, r, "https://release-assets.githubusercontent.com/package", http.StatusFound)
		case "release-assets.githubusercontent.com":
			w.Write(packet)
		default:
			t.Error("unexpected host")
		}
	}))
	srv.StartTLS()
	defer srv.Close()
	pool := x509.NewCertPool()
	pool.AddCert(srv.Certificate())
	tr := &http.Transport{TLSClientConfig: &tls.Config{RootCAs: pool, ServerName: srv.Certificate().DNSNames[0]}, DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, "tcp", srv.Listener.Addr().String())
	}}
	old := http.DefaultTransport
	http.DefaultTransport = tr
	defer func() { http.DefaultTransport = old; tr.CloseIdleConnections() }()
	if !d.Run("beta", "").OK {
		t.Fatal("queue")
	}
	d.process(github, nil, nil)
	b, e := os.ReadFile(d.path(onlinePackage))
	if e != nil || !bytes.Equal(b, packet) || d.job().Phase != "ready" {
		t.Fatal(d.job().Phase, e)
	}
}
