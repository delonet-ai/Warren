package lab

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"syscall"
	"time"

	"warren/core/routing"
	"warren/core/state"
)

var errHopProfile = failure(3, "Нужен согласованный активный профиль с разрешённым выходом общего пула без автоматической геополитики.")
var ErrHopDomain = failure(4, "Не подтверждена проверка HTTPS по доменному имени через Hop.")
var ErrHopProbe = failure(4, "Не подтверждены HTTPS, UDP или адрес конечного VPS.")

func HopRecord() (state.Record, error) {
	s, _, e := OpenPersistent(PersistentRoot)
	if e != nil {
		return state.Record{}, errHopProfile
	}
	snap, e := s.Status()
	r := snap.Record
	if e != nil || !r.Enabled || r.Active == "" || r.Pending != nil || r.Protection != "active" {
		return r, errHopProfile
	}
	return r, nil
}

// Build the same change as the catalog editor. Never extend the IP allowlist
// or change the priority selector, feeds or rules to make a probe succeed.
func HopCandidate(base state.Record, routes HopRoutes, checkpoint func(string) error) (string, error) {
	s, p, e := OpenPersistent(PersistentRoot)
	if e != nil {
		return "", errHopProfile
	}
	r, e := HopRecord()
	if e != nil || r.Sequence != base.Sequence || r.Active != base.Active || r.Active != r.Desired {
		return "", errHopProfile
	}
	ed, e := openEditor(s, p, r)
	if e != nil {
		return "", errHopProfile
	}
	ips, e := ed.binding.expectedExits()
	if e != nil || !slices.Contains(ips, routes.Exit) || ed.binding.ProbeGroup != "general" || ed.binding.PriorityGroup == "general" {
		return "", errHopProfile
	}
	for _, g := range ed.settings {
		// An automatic catalog in a different group could pick up a
		// newly added or released endpoint during the profile change.
		if g.Geo != nil && (g.ID == "general" && !routes.Replace || routes.Reverse != "" && g.Geo.GeoFilterConfig.Catalog) {
			return "", errHopProfile
		}
	}
	for _, ep := range ed.model.Endpoints {
		if !routes.Replace && (ep.ID == routes.Hop || ep.ID == routes.Reverse) {
			return "", errHopProfile
		}
	}
	if routes.Direct != "" {
		if _, _, err := ed.directPath(routes.Direct, routes.Exit); err != nil {
			return "", err
		}
	}
	change := routes.change(r.Sequence)
	if routes.Replace {
		// Only replace previously owned catalog entries. Keep all group settings,
		// users, selected paths, exclusions and feeds on their stable IDs.
		for i, item := range change.Exits {
			if !slices.ContainsFunc(ed.model.Endpoints, func(ep routing.Endpoint) bool { return ep.ID == item.ID && ep.Via == "" && !ep.TransitOnly }) {
				return "", errHopProfile
			}
			change.Exits[i].Group = "catalog"
		}
		change.Groups = nil
		change.Routing = nil
	}
	next, e := ed.build(change)
	if e != nil {
		return "", errHopProfile
	}
	if checkpoint == nil {
		return next.plan.CandidateHash, nil
	}
	gen, e := next.stageWithCheckpoint(s, filepath.Join(p.root, "objects", PatchedEngineSHA256, "mihomo"), r.Revision, checkpoint)
	if e != nil {
		return "", errHopProfile
	}
	return gen.ID, nil
}

func HopStagePrevious(base, active string, checkpoint func(string) error) (string, error) {
	s, _, e := OpenPersistent(PersistentRoot)
	if e != nil {
		return "", errHopProfile
	}
	r, e := HopRecord()
	if e != nil || r.Desired != active {
		return "", errHopProfile
	}
	g, e := s.StageRestore(base, active, r.Revision, r.Sequence, checkpoint)
	if e != nil {
		return "", errHopProfile
	}
	return g.ID, nil
}

func HopApply(id string) error {
	s, p, e := OpenPersistent(PersistentRoot)
	if e != nil {
		return errHopProfile
	}
	r, e := HopRecord()
	if e != nil || r.Desired != id {
		return errHopProfile
	}
	if r.Active == id {
		return nil
	}
	for i := 0; i < 12; i++ {
		e = state.NewCoordinator(s, p).ApplyReviewed(r.Revision, r.Sequence, id)
		if e != state.ErrBusy {
			break
		}
		time.Sleep(150 * time.Millisecond)
	}
	if e != nil {
		return failure(4, "Активация маршрута не подтверждена. Проверьте откат на R5S.")
	}
	return nil
}

// Keep a TLS connection open during the two SSH observations. A correct
// address alone cannot distinguish another role terminating at the same E.
func hopTrace(port int, proxy bool, exit string, observe func() error) error {
	tr := &http.Transport{}
	addr := fmt.Sprintf("127.0.0.1:%d", port)
	if proxy {
		u, _ := url.Parse("http://" + addr)
		tr.Proxy = http.ProxyURL(u)
	} else {
		tr.DialContext = func(ctx context.Context, _, _ string) (net.Conn, error) {
			return (&net.Dialer{}).DialContext(ctx, "tcp4", addr)
		}
	}
	defer tr.CloseIdleConnections()
	ctx, cancel := context.WithTimeout(context.Background(), 25*time.Second)
	defer cancel()
	req, _ := http.NewRequestWithContext(ctx, "GET", "https://1.1.1.1/cdn-cgi/trace", nil)
	resp, e := tr.RoundTrip(req)
	if e != nil {
		return ErrHopProbe
	}
	defer resp.Body.Close()
	b, e := io.ReadAll(io.LimitReader(resp.Body, 8193))
	ip, _ := traceCountry(string(b))
	if e != nil || len(b) > 8192 || resp.StatusCode != 200 || ip != exit {
		return ErrHopProbe
	}
	return observe()
}

func HopLive(exit string, observe func() error) error {
	if e := probeHopDomain(1537); e != nil {
		return e
	}
	return hopTrace(1537, true, exit, observe)
}

// Private one-endpoint Mihomo instance. No system DNS, nft, controller,
// global routing change or credential in argv. Both listeners are loopback.
func HopProbe(link, exit string, observe func() error) (string, error) {
	ep, c, e := parseLink(link)
	if e != nil {
		return "", errHopProfile
	}
	return probePath(ep, c, exit, observe, false)
}

func (ed *editor) directPath(id, exit string) (routing.Endpoint, routing.Credential, error) {
	for _, g := range ed.model.Groups {
		if g.ID != "general" && slices.Contains(g.Members, id) {
			return routing.Endpoint{}, routing.Credential{}, errHopProfile
		}
	}
	for _, ep := range ed.model.Endpoints {
		if ep.ID == id && ep.Server == exit && ep.Via == "" && !ep.TransitOnly {
			if c, ok := ed.creds[ep.CredentialRef]; ok && c.ShortID != nil {
				return ep, c, nil
			}
		}
	}
	return routing.Endpoint{}, routing.Credential{}, errHopProfile
}

func HopDirectProbe(base string, seq uint64, id, exit string) (string, error) {
	s, p, e := OpenPersistent(PersistentRoot)
	if e != nil {
		return "", errHopProfile
	}
	r, e := HopRecord()
	if e != nil || r.Active != base || r.Desired != base || r.Sequence != seq {
		return "", errHopProfile
	}
	ed, e := openEditor(s, p, r)
	if e != nil {
		return "", errHopProfile
	}
	ep, c, e := ed.directPath(id, exit)
	if e != nil {
		return "", e
	}
	return probePath(ep, c, exit, func() error { return nil }, true)
}

func probePath(ep routing.Endpoint, c routing.Credential, exit string, observe func() error, optional bool) (string, error) {
	if c.ShortID == nil {
		return "", errHopProfile
	}
	binary := filepath.Join(PersistentRoot, "objects", PatchedEngineSHA256, "mihomo")
	engine, e := os.Open(binary)
	if e != nil {
		return "", errHopProfile
	}
	h := sha256.New()
	_, e = io.Copy(h, engine)
	engine.Close()
	if e != nil || fmt.Sprintf("%x", h.Sum(nil)) != PatchedEngineSHA256 {
		return "", errHopProfile
	}
	dir, e := os.MkdirTemp("", "warren-hop-")
	if e != nil {
		return "", errHopProfile
	}
	defer os.RemoveAll(dir)
	const port = 28532
	type object = map[string]any
	listeners := []object{}
	for i, network := range []string{"tcp", "udp"} {
		listeners = append(listeners, object{"type": "tunnel", "name": network, "listen": "127.0.0.1", "port": port + i, "network": []string{network}, "target": []string{"1.1.1.1:443", "1.1.1.1:53"}[i], "proxy": "hop"})
	}
	listeners = append(listeners, object{"type": "http", "name": "domain", "listen": "127.0.0.1", "port": port + 2, "proxy": "hop"})
	proxy := object{"name": "hop", "type": "vless", "server": ep.Server, "port": ep.Port, "udp": true, "tls": true, "uuid": c.UUID, "flow": c.Flow, "client-fingerprint": c.Fingerprint, "servername": c.ServerName, "packet-encoding": "xudp", "reality-opts": object{"public-key": c.PublicKey, "short-id": *c.ShortID}}
	data, _ := json.Marshal(object{"log-level": "silent", "ipv6": false, "geo-auto-update": false, "proxies": []object{proxy}, "listeners": listeners, "rules": []string{"MATCH,REJECT"}})
	config := filepath.Join(dir, "config.yaml")
	if os.WriteFile(config, data, 0600) != nil {
		return "", errHopProfile
	}
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, binary, "-d", dir, "-f", config)
	if cmd.Start() != nil {
		return "", errHopProfile
	}
	defer func() { cmd.Process.Kill(); cmd.Wait() }()
	time.Sleep(500 * time.Millisecond)
	sample := probeGeoExit("hop", port, 9*time.Second)
	if optional && sample.IP == "" && sample.UDP == "" && cmd.Process.Signal(syscall.Signal(0)) == nil {
		return "", nil
	}
	if sample.IP != exit || sample.UDP != exit || sample.Country == "" {
		return "", ErrHopProbe
	}
	if e = probeHopDomain(port + 2); e != nil {
		return "", e
	}
	return sample.Country, hopTrace(port, false, exit, observe)
}

func HopRetire(active, previous, original string) error {
	s, _, e := OpenPersistent(PersistentRoot)
	if e != nil {
		return errHopProfile
	}
	if e = s.RetirePrevious(active, previous, original); e != nil {
		return errHopProfile
	}
	return nil
}

// An IP literal does not exercise remote resolution. Probe a dual-stack
// hostname through the same listener and require the expected HTTPS response.
func probeHopDomain(port int) error {
	u, _ := url.Parse(fmt.Sprintf("http://127.0.0.1:%d", port))
	tr := &http.Transport{Proxy: http.ProxyURL(u), DisableKeepAlives: true}
	defer tr.CloseIdleConnections()
	ctx, cancel := context.WithTimeout(context.Background(), 9*time.Second)
	defer cancel()
	req, _ := http.NewRequestWithContext(ctx, "GET", "https://www.gstatic.com/generate_204", nil)
	resp, e := tr.RoundTrip(req)
	bad := ErrHopDomain
	if e != nil {
		return bad
	}
	defer resp.Body.Close()
	if resp.StatusCode != 204 {
		return bad
	}
	return nil
}

// Only the chosen paths enter the managed group. Direct references an
// existing catalog VLESS. No WAN action is ever added to the selector.
type HopRoutes struct {
	Replace                                      bool
	Hop, Link, Reverse, ReturnLink, Exit, Direct string
	Order                                        []string
	AutoReturn                                   bool
}

func (r HopRoutes) members() []string {
	if len(r.Order) == 0 {
		return []string{r.Hop, r.Reverse}
	}
	ids := map[string]string{"direct": r.Direct, "hop": r.Hop, "reverse": r.Reverse}
	var out []string
	for _, k := range r.Order {
		out = append(out, ids[k])
	}
	return out
}

func (r HopRoutes) change(seq uint64) PanelChange {
	if r.Reverse == "" {
		return PanelChange{Sequence: seq, Exits: []PanelExit{{ID: r.Hop, Group: "general", Link: r.Link}}, Groups: []PanelGroup{{Group: "general", Mode: "select", Member: r.Hop}}}
	}
	strategy := "priority"
	ids := r.members()
	group := routing.GroupChange{Op: "update", ID: "general", Mode: "urltest", Members: ids, Failover: &strategy}
	var exits []PanelExit
	if slices.Contains(ids, r.Hop) {
		exits = append(exits, PanelExit{ID: r.Hop, Group: "catalog", Link: r.Link})
	}
	exits = append(exits, PanelExit{ID: r.Reverse, Group: "catalog", Link: r.ReturnLink})
	if len(r.Order) > 0 {
		pp := &routing.PathPolicy{AutoReturn: r.AutoReturn}
		for i, k := range r.Order {
			pp.Paths = append(pp.Paths, routing.ExitPath{Endpoint: ids[i], Kind: k, IPv4: r.Exit})
		}
		group.PathPolicy = pp
	}
	return PanelChange{Sequence: seq, Exits: exits, Groups: []PanelGroup{{Group: "general", Allowed: []string{r.Exit}}},
		Routing: &routing.GroupChanges{Groups: []routing.GroupChange{group}}}
}

// Only a verified open gate and its exact generation count as selected.
// The inner selector alone keeps its old value during a blocked interval.
func HopSelected(generation string, pair HopRoutes) (string, error) {
	s, p, e := OpenPersistent(PersistentRoot)
	if e != nil {
		return "", errHopProfile
	}
	snap, e := s.Status()
	r := snap.Record
	if e != nil || r.Active != generation || r.Desired != generation || r.Pending != nil || !r.Enabled || r.Protection != "active" || generation == "" {
		return "", errHopProfile
	}
	choices := proxySnapshot(filepath.Join(p.work, generation, "run/controller.sock"))
	return pair.selected(choices, p.binding.PriorityGroup)
}

func (pair HopRoutes) selected(choices map[string]proxyChoice, priority string) (string, error) {
	group := choices["grp-general"]
	members := pair.members()
	var expected []string
	for _, id := range members {
		expected = append(expected, "ep-"+id)
	}
	if choices[routing.GateName("general", priority)].Now != "grp-general" || !slices.Equal(group.All, expected) {
		return "", errHopProfile
	}
	for _, id := range members {
		if group.Now == "ep-"+id {
			return id, nil
		}
	}
	return "", errHopProfile
}

// A link can be imported independently under another ID. Never remove a
// listener still referenced by an active catalog or a rollback snapshot.
func HopUnused(server string, port int) error {
	s, e := state.Open(PersistentRoot)
	if e != nil {
		return errHopProfile
	}
	r, e := HopRecord()
	if e != nil || r.Active != r.Desired || r.Pending != nil {
		return errHopProfile
	}
	for _, id := range []string{r.Active, r.Previous} {
		if id == "" {
			continue
		}
		if s.Verify(id) != nil {
			return errHopProfile
		}
		buf, e := privateFile(filepath.Join(PersistentRoot, "generations", id, "engine/model.json"), 4<<20)
		var model routing.Model
		if e != nil || json.Unmarshal(buf, &model) != nil {
			return errHopProfile
		}
		for _, v := range model.Endpoints {
			if v.Server == server && v.Port >= port && v.Port < port+5 {
				return errHopProfile
			}
		}
	}
	return nil
}

// Stop the group locally before attempting either SSH connection. A
// non-managed (legacy) group has no selector that can enforce this.
func HopQuarantine(id string) error {
	s, p, e := OpenPersistent(PersistentRoot)
	if e != nil {
		return e
	}
	scoped, e := p.forGeneration(id)
	if e != nil {
		return e
	}
	for _, g := range scoped.gates() {
		if g.id == "general" && g.geo != nil && g.geo.Main {
			return s.Quarantine(id, func() error { return g.set(filepath.Join(p.work, id), false) })
		}
	}
	return errHopProfile
}
