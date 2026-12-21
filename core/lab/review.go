package lab

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"time"
	"warren/core/routing"
	"warren/core/state"
)

func editable(r state.Record, b Binding) bool {
	return canStartPanel(r, b) || (b.DeviceIdentity != "" && r.Active != "" && r.Enabled && r.Protection == "active" && r.Pending == nil)
}

// Admin-only list pages and group IPs. No link, credentials, path or raw config.
func ReadPanelEntries(seq uint64, id string, offset int) (map[string]any, error) {
	s, p, e := OpenPersistent(PersistentRoot)
	if e != nil {
		return nil, e
	}
	snap, e := s.Status()
	r := snap.Record
	if e != nil || seq != r.Sequence || !editable(r, p.binding) {
		return nil, panelError("Обновите страницу")
	}
	base := r.Active
	if base == "" {
		base = r.Desired
	}
	p, e = p.forGeneration(base)
	if e != nil {
		return nil, e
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
		dns := plan.Model.Settings.DNS
		if len(dns.Bootstrap) == 1 && len(dns.Nameservers) == 1 {
			out["dns"], out["upstream"] = dns.Bootstrap[0], dns.Nameservers[0]
		}
		return out, nil
	}
	_, prepared, _, e := s.PanelPlan(r, true)
	if e != nil {
		return nil, e
	}
	return panelPage(prepared.Entries(id), offset)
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
	return "", panelError("Проверка устарела. Проверьте изменения ещё раз")
}

func PanelEdit(session, payload, token string) (map[string]any, error) {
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
			return nil, panelError("Состояние изменилось. Обновите страницу")
		}
		ed, e = openEditor(s, p, r)
	}
	if e != nil {
		return nil, e
	}
	next, e := ed.build(c)
	if e != nil {
		return nil, e
	}
	proof := pretty([]any{r.Installation, r.Active, r.Desired, payload, next.binding, next.plan.CandidateHash})
	key, e := review(panelRuntime, session, token, proof, time.Now())
	if e != nil {
		return nil, e
	}
	if token == "" {
		out := map[string]any{"token": key, "revision": r.Revision + 1, "apply": r.Active != "", "replace_staged": r.Active != "" && r.Active != r.Desired}
		summary := next.Summary()
		for _, k := range []string{"groups", "via", "managed_sources", "priority_group", "probe_group"} {
			out[k] = summary[k]
		}
		lists := []any{}
		for _, l := range next.plan.Snapshots {
			lists = append(lists, map[string]any{"id": l.ID, "count": l.Count})
		}
		out["lists"] = lists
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
