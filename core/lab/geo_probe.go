package lab

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"slices"
	"strings"
	"time"

	"warren/core/routing"
)

const geoFresh = 30 * time.Second

type geoSample struct {
	Control  string    `json:"control,omitempty"`
	Exit     string    `json:"exit"`
	IP       string    `json:"ip,omitempty"`
	UDP      string    `json:"udp,omitempty"`
	Country  string    `json:"country,omitempty"`
	MS       int64     `json:"ms"`
	Checked  time.Time `json:"checked"`
	Reason   string    `json:"reason,omitempty"`
	RetryTCP bool      `json:"retry_tcp,omitempty"`
	RetryUDP bool      `json:"retry_udp,omitempty"`
}

func (s geoSample) reason(g groupGate, now time.Time) string {
	if now.Before(s.Checked) || now.Sub(s.Checked) >= geoFresh {
		return "stale"
	}
	if s.IP == "" {
		return "tcp"
	}
	if s.UDP == "" {
		return "udp"
	}
	if s.UDP != s.IP {
		return "mismatch"
	}
	if g.geo.PathPolicy != nil && g.geo.PathPolicy.Address(s.Exit) != s.IP {
		return "unapproved"
	}
	if !slices.Contains(g.ips, s.IP) {
		return "unapproved"
	}
	if len(g.geo.GeoFilterConfig.Countries) == 0 && g.geo.Strategy != "" {
		return ""
	}
	if s.Country == "" {
		return "unknown"
	}
	for _, cc := range g.geo.GeoFilterConfig.Countries {
		if s.Country == cc {
			return ""
		}
	}
	return "country"
}

// Cloudflare reports the requesting exit in ip/loc. colo is the answering
// datacenter, not the country of the requester.
func traceCountry(body string) (string, string) {
	var ip, cc string
	haveIP, haveCC := false, false
	for line := range strings.SplitSeq(body, "\n") {
		k, v, _ := strings.Cut(strings.TrimSuffix(line, "\r"), "=")
		switch k {
		case "ip":
			if haveIP || routing.ValidateEgressIPs([]string{v}) != nil {
				return "", ""
			}
			ip, haveIP = v, true
		case "loc":
			if haveCC {
				return "", ""
			}
			haveCC = true
			if routing.CountryCode(v) {
				cc = v
			} else if v != "XX" && v != "" && v != "T1" {
				return "", ""
			}
		}
	}
	return ip, cc
}

func probeTCP(ctx context.Context, port int) (string, string, bool) {
	tr := &http.Transport{DisableKeepAlives: true, DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, "tcp4", fmt.Sprintf("127.0.0.1:%d", port))
	}}
	defer tr.CloseIdleConnections()
	req, _ := http.NewRequestWithContext(ctx, "GET", "https://1.1.1.1/cdn-cgi/trace", nil)
	resp, e := tr.RoundTrip(req)
	if e != nil {
		var op *net.OpError
		transient := errors.Is(e, context.DeadlineExceeded) || errors.Is(e, io.EOF) || errors.Is(e, io.ErrUnexpectedEOF) || errors.As(e, &op)
		return "", "", transient
	}
	defer resp.Body.Close()
	data, e := io.ReadAll(io.LimitReader(resp.Body, 8193))
	if e != nil || len(data) > 8192 || resp.StatusCode != 200 {
		return "", "", false
	}
	ip, cc := traceCountry(string(data))
	return ip, cc, false
}

// One CHAOS TXT question over UDP, through the same pinned endpoint. This
// observation can veto a TLS observation, never authorize an IP on its own.
const whoQuestion = "\x06whoami\x0acloudflare\x00\x00\x10\x00\x03"

func udpAddress(reply []byte, tx uint16) string {
	i := 12 + len(whoQuestion)
	u := binary.BigEndian.Uint16
	if len(reply) < i+12 || u(reply) != tx || u(reply[2:])&0xfa0f != 0x8000 || u(reply[4:]) != 1 || u(reply[6:]) != 1 || !bytes.Equal(reply[12:i], []byte(whoQuestion)) {
		return ""
	}
	name := whoQuestion[:len(whoQuestion)-4]
	switch {
	case u(reply[i:]) == 0xc00c:
		i += 2
	case bytes.HasPrefix(reply[i:], []byte(name)):
		i += len(name)
	default:
		return ""
	}
	if len(reply) < i+11 || u(reply[i:]) != 16 || u(reply[i+2:]) != 3 {
		return ""
	}
	n := int(u(reply[i+8:]))
	if n < 2 || i+10+n > len(reply) || int(reply[i+10])+1 != n {
		return ""
	}
	ip := string(reply[i+11 : i+10+n])
	a, e := netip.ParseAddr(ip)
	if e != nil || !a.Is4() {
		return ""
	}
	return a.String()
}
func probeUDP(ctx context.Context, port int) (string, bool) {
	c, e := (&net.Dialer{}).DialContext(ctx, "udp4", fmt.Sprintf("127.0.0.1:%d", port))
	if e != nil {
		return "", true
	}
	defer c.Close()
	deadline, ok := ctx.Deadline()
	if !ok || c.SetDeadline(deadline) != nil {
		return "", false
	}
	q := make([]byte, 12)
	if _, e = rand.Read(q[:2]); e != nil {
		return "", false
	}
	q[2], q[5] = 1, 1
	if _, e = c.Write(append(q, whoQuestion...)); e != nil {
		return "", true
	}
	var buf [2048]byte
	n, e := c.Read(buf[:])
	if e != nil {
		return "", true
	}
	return udpAddress(buf[:n], binary.BigEndian.Uint16(q)), false
}

// Retry only a missing transport response. Never discard a received
// observation (including an invalid reply) in favor of a later one.
// Both transports share the original six-second budget.
func probeTransport(ctx context.Context, attempt func(context.Context) (string, string, bool)) (string, string, bool) {
	first, cancel := context.WithTimeout(ctx, 3*time.Second)
	ip, cc, again := attempt(first)
	cancel()
	if !again || ip != "" || ctx.Err() != nil {
		return ip, cc, false
	}
	// A short pause avoids repeating an immediate connection reset in lockstep.
	select {
	case <-ctx.Done():
		return "", "", false
	case <-time.After(100 * time.Millisecond):
	}
	ip, cc, _ = attempt(ctx)
	return ip, cc, true
}

func probeGeoExit(id string, port int, budget time.Duration) geoSample {
	start := time.Now()
	ctx, cancel := context.WithTimeout(context.Background(), budget)
	defer cancel()
	type udpResult struct {
		ip    string
		retry bool
	}
	udp := make(chan udpResult, 1)
	go func() {
		addr, _, retry := probeTransport(ctx, func(c context.Context) (string, string, bool) {
			ip, again := probeUDP(c, port+1)
			return ip, "", again
		})
		udp <- udpResult{addr, retry}
	}()
	ip, cc, retry := probeTransport(ctx, func(c context.Context) (string, string, bool) { return probeTCP(c, port) })
	u := <-udp
	return geoSample{Exit: id, IP: ip, Country: cc, UDP: u.ip, RetryTCP: retry, RetryUDP: u.retry, MS: time.Since(start).Milliseconds(), Checked: time.Now()}
}
func (g groupGate) scanGeo() []geoSample {
	return g.probePool(g.geo.Candidates, 6*time.Second)
}
func (g groupGate) probePool(ids []string, budget time.Duration) []geoSample {
	return g.scanCandidates(ids, func(id string) geoSample { return probeGeoExit(id, g.ports[id], budget) })
}
func (g groupGate) scanCandidates(ids []string, probe func(string) geoSample) []geoSample {
	samples := make([]geoSample, len(ids))
	done := make(chan int, len(samples))
	for i, id := range ids {
		go func() { samples[i] = probe(id); done <- i }()
	}
	for range samples {
		<-done
	}
	return samples
}
