package lab

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/netip"
	"os"
	"path/filepath"
	"time"
	"warren/core/routing"
	"warren/core/state"
)

// These errors identify rejected operations before any change is published.
// Clients can offer a fresh read without guessing from localized text.
var (
	ErrPanelState  = panelError("Состояние изменилось. Загрузите актуальный профиль и проверьте изменения заново.")
	ErrPanelReview = panelError("Подтверждение устарело. Проверьте изменения ещё раз.")
)

func editable(r state.Record, b Binding) bool {
	return canStartPanel(r, b) || (b.DeviceIdentity != "" && r.Active != "" && r.Enabled && r.Protection == "active" && r.Pending == nil)
}

// Admin diagnostics only. Neither result controls capture or authorizes an exit.
type dnsResponse struct {
	Status   *int
	TC       bool
	Question []struct {
		Name          string
		Qtype, Qclass int
	}
	Answer []struct {
		Type int
		Data string
	}
}

func queryResolver(home, name string) (dnsResponse, bool) {
	raw, code, err := unixRequestTimeout(filepath.Join(home, "run/controller.sock"), "GET", "/dns/query?name="+name+"&type=A", 4*time.Second)
	var response dnsResponse
	ok := err == nil && code == 200 && json.Unmarshal(raw, &response) == nil && response.Status != nil && !response.TC
	return response, ok
}

func resolverAnswer(home string) bool {
	response, ok := queryResolver(home, "example.org")
	if !ok || *response.Status != 0 {
		return false
	}
	for _, rr := range response.Answer {
		if ip, err := netip.ParseAddr(rr.Data); err == nil && rr.Type == 1 && ip.Is4() && publicFeedIP(ip) {
			return true
		}
	}
	return false
}

// A random label avoids reusing a cached A record for example.org. An
// upstream resolver may still synthesize a negative response locally.
func resolverFresh(home string) bool {
	var nonce [12]byte
	if _, err := rand.Read(nonce[:]); err != nil {
		return false
	}
	name := "wrn-" + hex.EncodeToString(nonce[:]) + ".example.org"
	r, ok := queryResolver(home, name)
	if !ok || (*r.Status != 0 && *r.Status != 3) || len(r.Answer) != 0 || len(r.Question) != 1 {
		return false
	}
	q := r.Question[0]
	return q.Name == name+"." && q.Qtype == 1 && q.Qclass == 1
}

// Admin-only list pages and group IPs. No link, credentials, path or raw config.
func ReadPanelEntries(seq uint64, id string, offset int, filter, other string) (map[string]any, error) {
	s, p, e := OpenPersistent(PersistentRoot)
	if e != nil {
		return nil, e
	}
	snap, e := s.Status()
	r := snap.Record
	if e != nil || seq != r.Sequence || !editable(r, p.binding) {
		return nil, ErrPanelState
	}
	base := r.Active
	if base == "" {
		base = r.Desired
	}
	p, e = p.forGeneration(base)
	if e != nil {
		return nil, e
	}
	// Reserved ID outside the list-name grammar, available on existing
	// installations without replacing the RPC wrapper or widening its ACL.
	if id == "@dns" {
		if offset != 0 || filter != "" || other != "" || r.Active == "" || r.Pending != nil || !r.Enabled {
			return nil, ErrPanelState
		}
		pid := p.generationPID(r.Active)
		if pid <= 1 {
			return nil, ErrPanelState
		}
		home := filepath.Join(p.work, r.Active)
		// Keep both probes within the same RPC time budget.
		fresh := make(chan bool, 1)
		go func() { fresh <- resolverFresh(home) }()
		ok := resolverAnswer(home)
		newAnswer := <-fresh
		if current, e := s.Status(); e != nil || current.Record.Sequence != seq || p.generationPID(r.Active) != pid {
			return nil, ErrPanelState
		}
		return map[string]any{"resolver_answer": ok, "resolver_fresh": newAnswer}, nil
	}
	if id == "" && offset == 0 {
		ips, e := p.binding.expectedExits()
		if e != nil {
			return nil, e
		}
		plan, _, _, err := s.PanelPlan(r, false)
		if err != nil {
			return nil, err
		}
		out := map[string]any{"general": ips, "ai": p.binding.PriorityIPv4s}
		if servers := currentVPNDNS(); len(servers) > 0 {
			out["vivpn_dns"] = servers
		}
		paths := map[string]*routing.PathPolicy{}
		custom := map[string][]string{}
		for _, g := range p.settings {
			if g.Geo != nil && g.Geo.PathPolicy != nil {
				paths[g.ID] = g.Geo.PathPolicy
			}
			if g.ViVPN != nil {
				out["vivpn"] = g.ViVPN
			}
			if g.Allowed != nil {
				custom[g.ID] = g.Allowed
			}
		}
		out["custom"] = custom
		if len(paths) > 0 {
			out["path_policies"] = paths
		}
		for _, v := range p.settings {
			if v.Geo != nil && r.Active != "" {
				if reply, err := p.geoCall(geoRequest{Sequence: seq}); err == nil {
					out["geo"] = reply.Groups
				}
				break
			}
		}
		dns := plan.Model.Settings.DNS
		if len(dns.Bootstrap) == 1 && len(dns.Nameservers) == 1 {
			out["dns"], out["upstream"] = dns.Bootstrap[0], dns.Nameservers[0]
		}
		return out, nil
	}
	plan, prepared, _, e := s.PanelPlan(r, true)
	if e != nil {
		return nil, e
	}
	return selectionPage(plan.Model, prepared, id, offset, filter, other)
}
func panelPage(rows []string, offset int) (map[string]any, error) {
	if offset < 0 || offset >= len(rows) {
		return nil, panelError("Нет такой страницы")
	}
	end, n := offset, 0
	for end < len(rows) && n+len(rows[end])+1 <= maxPageBytes {
		n += len(rows[end]) + 1
		end++
	}
	if end == offset {
		return nil, panelError("Слишком длинная запись")
	}
	return map[string]any{"entries": rows[offset:end], "next": end, "total": len(rows)}, nil
}

// One pending review per LuCI session. Keep only the nonce-bound digest in
// volatile storage. A single successful unlink consumes the approval.
func review(dir, session, token string, data []byte, now time.Time) (string, error) {
	if e := os.Mkdir(dir, 0700); e != nil && !os.IsExist(e) {
		return "", e
	}
	if e := privateDir(dir); e != nil {
		return "", e
	}
	key := sha256.Sum256([]byte(session))
	file := filepath.Join(dir, hex.EncodeToString(key[:]))
	create := token == ""
	if create {
		var random [16]byte
		if _, e := rand.Read(random[:]); e != nil {
			return "", e
		}
		token = hex.EncodeToString(random[:])
	}
	hash := sha256.New()
	hash.Write([]byte(token))
	hash.Write(data)
	want := hex.EncodeToString(hash.Sum(nil))
	if create {
		return token, atomicPrivate(file, []byte(want))
	}
	info, e := os.Lstat(file)
	if e == nil && now.Sub(info.ModTime()) >= 0 && now.Sub(info.ModTime()) < 5*time.Minute {
		saved, e := privateFile(file, 64)
		if e == nil && string(saved) == want && os.Remove(file) == nil {
			return token, nil
		}
	}
	return "", ErrPanelReview
}

func PanelEdit(session, payload, token string) (map[string]any, error) {
	var req geoRequest
	if len(payload) <= 2048 && routing.DecodeObject([]byte(payload), &req) == nil && req.Action != nil {
		return panelGeoEdit(session, payload, token, req)
	}
	var c PanelChange
	if len(payload) > 24576 || routing.DecodeObject([]byte(payload), &c) != nil {
		return nil, panelError("Проверьте формат и размер данных")
	}
	var s *state.Store
	var p *PersistentBackend
	var r state.Record
	var ed *editor
	var e error
	if c.Sequence == 0 {
		b, err := setupBinding()
		if err != nil {
			return nil, err
		}
		ed, e = newEditor(b, c)
	} else {
		s, p, e = OpenPersistent(PersistentRoot)
		if e != nil {
			return nil, e
		}
		snap, err := s.Status()
		r = snap.Record
		if err != nil || r.Sequence != c.Sequence || !editable(r, p.binding) {
			return nil, ErrPanelState
		}
		ed, e = openEditor(s, p, r)
	}
	if e != nil {
		return nil, e
	}
	if c.Single != nil {
		if e = ed.prepareSingle(&c, panelRuntime, session, token, feedClient([]string{c.DNS})); e != nil {
			return nil, e
		}
	}
	var delta *feedDelta
	if c.Feed != nil {
		if c.Device != nil || c.RuleOrder != nil || c.Selection != nil || c.Routing != nil || s == nil || c.Client != "" || c.DNS != "" || c.Upstream != "" || c.Full != nil || len(c.Lists)+len(c.Exits)+len(c.Groups) > 0 {
			return nil, panelError("Подписку настраивают отдельно после создания профиля")
		}
		delta, e = ed.panelFeed(s, r, p.root, session, token, *c.Feed)
		if e != nil {
			return nil, e
		}
	}
	next, e := ed.build(c)
	if e != nil {
		if hint := routing.GroupConflictHint(e); hint != "" {
			return nil, panelError(hint)
		}
		return nil, e
	}
	proof := pretty([]any{r.Installation, r.Active, r.Desired, payload, next.binding, next.plan.CandidateHash, next.policy})
	key, e := review(panelRuntime, session, token, proof, time.Now())
	if e != nil {
		return nil, e
	}
	if token == "" {
		out := map[string]any{"token": key, "revision": r.Revision + 1, "apply": r.Active != "", "replace_staged": r.Active != "" && r.Active != r.Desired}
		if delta != nil {
			out["feed"] = delta
		}
		summary := next.Summary()
		for _, k := range []string{"catalog", "groups", "via", "managed_sources", "priority_group", "probe_group"} {
			out[k] = summary[k]
		}
		lists := []any{}
		for _, l := range next.plan.Snapshots {
			lists = append(lists, map[string]any{"id": l.ID, "count": l.Count})
		}
		out["lists"] = lists
		if s != nil {
			out["effects"] = routeEffects(ed.baseline, next)
		}
		return out, nil
	}
	var g state.Generation
	if s == nil {
		g, e = next.Install(SetupEngine)
		if e == nil {
			_ = os.Remove(SetupEngine)
			_ = os.Remove(filepath.Dir(SetupEngine))
		}
	} else {
		g, e = next.stage(s, filepath.Join(p.root, "objects", PatchedEngineSHA256, "mihomo"), r.Revision)
		if e == nil && r.Active != "" {
			return panelLaunch(r.Sequence+1, g.ID, false)
		}
	}
	if e != nil {
		return nil, failure(4, "Операция не подтверждена. Обновите состояние и проверьте диагностику")
	}
	return map[string]any{"saved": true, "revision": g.Revision}, nil
}

// ReviewService keeps a separate, single-use approval for management tasks.
// Routing previews and SSH operations can never authorize one another.
func ReviewService(session, token string, data []byte) (string, error) {
	return review("/tmp/warren-service-reviews", session, token, data, time.Now())
}
