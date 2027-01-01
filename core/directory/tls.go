package directory

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"io"
	"math/big"
	"net"
	"net/http"
	"os"
	"strings"
	"time"
)

type identity struct {
	Address    string
	Cert, Seed []byte
}

func generate(address string) (identity, error) {
	pub, key, e := ed25519.GenerateKey(rand.Reader)
	if e != nil {
		return identity{}, Denied
	}
	now := time.Now()
	x := &x509.Certificate{SerialNumber: big.NewInt(now.UnixNano()), NotBefore: now.Add(-time.Hour), NotAfter: now.AddDate(5, 0, 0), KeyUsage: x509.KeyUsageDigitalSignature}
	if address != "" {
		x.IPAddresses = []net.IP{net.ParseIP(address)}
		x.ExtKeyUsage = []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}
	} else {
		x.ExtKeyUsage = []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth}
	}
	der, e := x509.CreateCertificate(rand.Reader, x, x, pub, key)
	if e != nil {
		return identity{}, Denied
	}
	return identity{address, der, key.Seed()}, nil
}
func (i identity) pair() (tls.Certificate, error) {
	if len(i.Seed) != ed25519.SeedSize {
		return tls.Certificate{}, Denied
	}
	return tls.Certificate{Certificate: [][]byte{i.Cert}, PrivateKey: ed25519.NewKeyFromSeed(i.Seed)}, nil
}

type request struct {
	ID     string
	Secret []byte
}

func (s Store) Server(address string) (*http.Server, error) {
	if !public(address) {
		return nil, Denied
	}
	f, e := lock(s.Root)
	if e != nil {
		return nil, e
	}
	defer f.Close()
	var i identity
	if e = read(s.Root, "server", &i); os.IsNotExist(e) {
		i, e = generate(address)
		if e != nil {
			return nil, e
		}
		raw, _ := json.Marshal(i)
		e = write(s.Root, "server", raw)
	}
	if e != nil || i.Address != address {
		return nil, Denied
	}
	pair, e := i.pair()
	if e != nil {
		return nil, e
	}
	// TLS proves possession of the presented device key. The registry below
	// authenticates that key against either a single-use grant or its binding.
	cfg := &tls.Config{MinVersion: tls.VersionTLS13, ClientAuth: tls.RequireAnyClientCert, Certificates: []tls.Certificate{pair}, SessionTicketsDisabled: true}
	return &http.Server{Addr: ":" + Port, TLSConfig: cfg, ReadTimeout: 6 * time.Second, WriteTimeout: 6 * time.Second, IdleTimeout: 10 * time.Second, MaxHeaderBytes: 4096, Handler: s}, nil
}
func (s Store) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if r.Method == "POST" && r.URL.RequestURI() == "/v1/catalog" && r.TLS != nil && len(r.TLS.PeerCertificates) == 1 {
		cert := r.TLS.PeerCertificates[0]
		var req request
		body, e := io.ReadAll(http.MaxBytesReader(w, r.Body, 2048))
		if _, ok := cert.PublicKey.(ed25519.PublicKey); ok && e == nil && json.Unmarshal(body, &req) == nil {
			c, e := s.claim(req.ID, hash(cert.RawSubjectPublicKeyInfo), req.Secret, time.Now())
			if e == nil {
				w.Header().Set("Content-Type", "application/json")
				json.NewEncoder(w).Encode(c)
				return
			}
		}
	}
	w.WriteHeader(http.StatusForbidden)
}

type device struct {
	Identity identity
	Ticket   ticket
	Revision uint64
	Digest   string
}

func ticketFrom(code string) (ticket, error) {
	var t ticket
	if len(code) > 4096 || !strings.HasPrefix(code, "W2.") {
		return t, Denied
	}
	data, e := base64.RawURLEncoding.Strict().DecodeString(code[3:])
	if e != nil || json.Unmarshal(data, &t) != nil || !idPattern.MatchString(t.ID) || !public(t.Address) || len(t.Secret) != 32 {
		return ticket{}, Denied
	}
	cert, e := x509.ParseCertificate(t.Root)
	if e != nil || cert.VerifyHostname(t.Address) != nil {
		return ticket{}, Denied
	}
	return t, nil
}
func Fetch(ctx context.Context, dir, code string) (Catalog, error) { return fetch(ctx, dir, code, nil) }
func fetch(ctx context.Context, dir, code string, dial func(context.Context, string, string) (net.Conn, error)) (Catalog, error) {
	var empty Catalog
	t, e := ticketFrom(code)
	if e != nil {
		return empty, e
	}
	return contact(ctx, dir, t, dial)
}
func contact(ctx context.Context, dir string, t ticket, dial func(context.Context, string, string) (net.Conn, error)) (Catalog, error) {
	var empty Catalog
	if !public(t.Address) || !idPattern.MatchString(t.ID) {
		return empty, Denied
	}
	f, e := lock(dir)
	if e != nil {
		return empty, e
	}
	defer f.Close()
	file := t.ID + ".json"
	var d device
	e = read(dir, file, &d)
	if os.IsNotExist(e) {
		d.Ticket = t
		d.Ticket.Secret = nil
		d.Identity, e = generate("")
		if e != nil {
			return empty, e
		}
		// Persist the key before making a request, including before a lost reply.
		raw, _ := json.Marshal(d)
		e = write(dir, file, raw)
	}
	if e != nil || d.Ticket.ID != t.ID || d.Ticket.Address != t.Address || !bytes.Equal(d.Ticket.Root, t.Root) {
		return empty, Denied
	}
	pair, e := d.Identity.pair()
	if e != nil {
		return empty, e
	}
	roots := x509.NewCertPool()
	cert, err := x509.ParseCertificate(t.Root)
	if err != nil {
		return empty, Denied
	}
	roots.AddCert(cert)
	transport := &http.Transport{DialContext: dial, DisableKeepAlives: true, TLSClientConfig: &tls.Config{MinVersion: tls.VersionTLS13, RootCAs: roots, Certificates: []tls.Certificate{pair}}}
	client := http.Client{Timeout: 5 * time.Second, Transport: transport, CheckRedirect: func(*http.Request, []*http.Request) error { return Denied }}
	if d.Revision > 0 {
		t.Secret = nil
	}
	payload, _ := json.Marshal(request{t.ID, t.Secret})
	req, e := http.NewRequestWithContext(ctx, "POST", "https://"+t.Address+":"+Port+"/v1/catalog", bytes.NewReader(payload))
	if e != nil {
		return empty, Denied
	}
	resp, e := client.Do(req)
	if e != nil {
		return empty, Denied
	}
	defer resp.Body.Close()
	var c Catalog
	data, e := io.ReadAll(io.LimitReader(resp.Body, 65537))
	if e != nil || resp.StatusCode != 200 || len(data) > 65536 || json.Unmarshal(data, &c) != nil || !c.valid() || c.ID != t.ID || c.Revision < d.Revision || c.Revision == d.Revision && d.Digest != hash(data) {
		return empty, Denied
	}
	d.Revision = c.Revision
	d.Digest = hash(data)
	raw, _ := json.Marshal(d)
	if write(dir, file, raw) != nil {
		return empty, Denied
	}
	return c, nil
}

// Refresh uses the stored public trust anchor and device key. The invitation
// secret is never stored on the receiving router.
func Refresh(ctx context.Context, dir, id string) (Catalog, error) {
	if !idPattern.MatchString(id) {
		return Catalog{}, Denied
	}
	var d device
	if read(dir, id+".json", &d) != nil || d.Ticket.ID != id || d.Revision == 0 {
		return Catalog{}, Denied
	}
	return contact(ctx, dir, d.Ticket, nil)
}
func Saved(dir string) []string {
	var ids []string
	entries, e := os.ReadDir(dir)
	if e != nil {
		return nil
	}
	for _, f := range entries {
		id := strings.TrimSuffix(f.Name(), ".json")
		if !idPattern.MatchString(id) || id == f.Name() {
			continue
		}
		var d device
		if read(dir, f.Name(), &d) == nil && d.Revision != 0 && d.Ticket.ID == id {
			ids = append(ids, id)
		}
	}
	return ids
}

func ValidDevice(id string, raw []byte) bool {
	var d device
	if !idPattern.MatchString(id) || len(raw) > 128<<10 || json.Unmarshal(raw, &d) != nil || d.Ticket.ID != id || !public(d.Ticket.Address) || len(d.Ticket.Secret) > 0 || d.Revision == 0 || len(d.Digest) != 64 || len(d.Identity.Seed) != 32 {
		return false
	}
	cert, e := x509.ParseCertificate(d.Ticket.Root)
	if e != nil || cert.VerifyHostname(d.Ticket.Address) != nil {
		return false
	}
	peer, e := x509.ParseCertificate(d.Identity.Cert)
	if e != nil {
		return false
	}
	key, ok := peer.PublicKey.(ed25519.PublicKey)
	return ok && key.Equal(ed25519.NewKeyFromSeed(d.Identity.Seed).Public())
}
