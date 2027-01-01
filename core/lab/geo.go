package lab

import (
	"bytes"
	"crypto/rand"
	"encoding/hex"
	"path/filepath"
	"slices"
	"time"

	"warren/core/state"
)

type geoAction struct {
	Group   string `json:"group"`
	Exit    string `json:"exit,omitempty"`
	IP      string `json:"ip,omitempty"`
	Country string `json:"country,omitempty"`
	Unknown bool   `json:"allow_unknown,omitempty"`
	Minutes int    `json:"minutes,omitempty"`
	Nonce   string `json:"nonce"`
	Revoke  bool   `json:"revoke,omitempty"`
}

type geoLease struct {
	Exit, IP, Country string
	Until             time.Time
}

// Only the running supervisor owns these values. A new generation or process
// starts with closed selectors, no samples, no grants and a new nonce.
type geoState struct {
	failover   failoverState
	pid        int
	generation string
	sequence   uint64
	nonce      string
	samples    []geoSample
	scan       <-chan []geoSample
	next       time.Time
	dirty      bool
	selected   geoSample
	lease      *geoLease
	guard      *geoGuard
	history    geoHistory
}

func (s *geoState) rotate() {
	var buf [16]byte
	rand.Read(buf[:])
	s.nonce = hex.EncodeToString(buf[:])
}
func (s *geoState) authorize(g groupGate, a geoAction, now time.Time) error {
	if a.Group != g.id || a.Nonce == "" || a.Nonce != s.nonce {
		return panelError("Состояние группы изменилось. Обновите проверку")
	}
	if a.Revoke {
		if s.lease == nil {
			return panelError("Временного разрешения уже нет")
		}
		s.lease = nil
		s.rotate()
		return nil
	}
	if s.failover.confirming {
		return panelError("Идёт проверка резерва")
	}
	if s.lease != nil || !slices.Contains([]int{5, 15, 60}, a.Minutes) {
		return panelError("Выберите 5, 15 или 60 минут. Продление активного разрешения запрещено")
	}
	for _, v := range s.samples {
		if v.Exit != a.Exit || v.IP != a.IP || v.Country != a.Country {
			continue
		}
		why := v.reason(g, now)
		switch why {
		case "country":
		case "unknown":
			if !a.Unknown {
				return panelError("Подтвердите разрешение для неизвестной страны.")
			}
		case "mismatch":
			return panelError("Адреса HTTPS и UDP расходятся. Временное разрешение недоступно.")
		case "unapproved":
			return panelError("Сначала добавьте проверенный IPv4 в разрешённые адреса группы.")
		case "stale", "tcp", "udp":
			return panelError("Дождитесь успешной проверки HTTPS и UDP и обновите данные.")
		default:
			return panelError("Страна выхода уже разрешена.")
		}
		s.lease = &geoLease{v.Exit, v.IP, v.Country, now.Add(time.Duration(a.Minutes) * time.Minute)}
		s.rotate()
		return nil
	}
	return panelError("Проверьте выход, адрес, страну и подтверждение неизвестной страны")
}

// Auto keeps a verified path until it fails, avoiding session churn due to
// small RTT changes. Manual mode permits only the first pinned member.
func (s *geoState) choose(g groupGate, now time.Time) geoSample {
	if l := s.lease; l != nil {
		if now.Before(l.Until) && !s.guardLost() {
			for _, v := range s.samples {
				if v.Exit == l.Exit && v.IP == l.IP && v.Country == l.Country {
					if reason := v.reason(g, now); reason == "country" || reason == "unknown" {
						return v
					}
				}
			}
		}
		s.lease = nil
		s.rotate()
	}
	f := &s.failover
	managed := g.geo.Strategy != ""
	if managed && f.confirming {
		return geoSample{}
	}
	if managed && g.geo.PathPolicy != nil {
		return s.choosePath(g, now)
	}
	var best geoSample
	for _, v := range s.samples {
		if v.reason(g, now) != "" || !g.geo.Auto && v.Exit != g.geo.Candidates[0] {
			continue
		}
		if v.Exit == s.selected.Exit {
			return v
		}
		if managed {
			if f.probation[v.Exit] > 0 {
				continue
			}
			if v.Exit == f.previous {
				return v
			}
			if best.Exit == "" || g.geo.Strategy == "latency" && f.score(v, now) < f.score(best, now) {
				best = v
			}
			continue
		}
		if best.Exit == "" || v.MS < best.MS {
			best = v
		}
	}
	return best
}

func (g groupGate) pin(home, id string) error {
	if !slices.Contains(g.geo.Candidates, id) {
		return failure(5, "выход вне пула")
	}
	socket := filepath.Join(home, "run/controller.sock")
	path := "/proxies/grp-" + g.id
	want := "ep-" + id
	members := make([]string, len(g.geo.Candidates))
	for i, k := range g.geo.Candidates {
		members[i] = "ep-" + k
	}
	read := func() (string, error) {
		choice := proxySnapshot(socket)["grp-"+g.id]
		if !slices.Equal(choice.All, members) || !slices.Contains(members, choice.Now) {
			return "", failure(5, "состав пула изменился")
		}
		return choice.Now, nil
	}
	current, e := read()
	if e != nil || current == want {
		return e
	}
	_, code, e := unixJSON(socket, "PUT", path, bytes.NewReader(pretty(map[string]string{"name": want})), time.Second)
	if e != nil || code != 204 {
		return failure(5, "не удалось закрепить выход")
	}
	if current, e = read(); e != nil || current != want {
		return failure(5, "не подтверждён выбранный выход")
	}
	return nil
}

// The caller holds the journal lock and has checked the process identity.
// Always close and drain the old path before switching the inner selector.
func (s *geoState) apply(g groupGate, home string, now time.Time, force bool) (err error) {
	old := s.selected
	reason := s.pathReason(g, old, now)
	if s.failover.previous != "" && old.Exit == "" {
		reason = s.failover.suspect
	}
	if s.history.granted {
		reason = s.leaseReason(g, now)
	}
	defer func() { s.applied(old, reason, err) }()
	pick := s.choose(g, now)
	if old.Exit != "" && pick.Exit != "" && old.Exit != pick.Exit && g.geo.PathPolicy != nil && reason == "" {
		reason = "priority"
	}
	if s.lease == nil && s.guard != nil {
		force = true
	}
	moved := old.Exit != pick.Exit || old.IP != pick.IP || old.Country != pick.Country
	if force || moved || pick.Exit == "" {
		if e := g.set(home, false); e != nil {
			return e
		}
		s.selected = geoSample{}
		if s.lease == nil {
			s.stopGuard(true)
		}
	}
	if pick.Exit == "" {
		return nil
	}
	if !force && !moved {
		choice := proxySnapshot(filepath.Join(home, "run/controller.sock"))["grp-"+g.id]
		if choice.Now == "ep-"+pick.Exit {
			if gate, e := g.selection(home); e == nil && gate == "grp-"+g.id {
				s.selected = pick
				return nil
			}
		}
		reason = "selector"
		// An independent guard or an operator closed a temporary route.
		// Do not reopen it from a cached sample.
		if s.lease != nil {
			s.lease = nil
			s.rotate()
		}

		if e := g.set(home, false); e != nil {
			return e
		}
		s.selected = geoSample{}
		s.stopGuard(true)
		return nil
	}
	if s.selected.Exit == "" {
		if e := g.pin(home, pick.Exit); e != nil {
			return e
		}
	}
	// Recheck against the same previous selection used before closing the gate.
	if g.geo.PathPolicy != nil {
		s.selected = old
	}
	check := s.choose(g, time.Now())
	s.selected = geoSample{}
	if check.Exit != pick.Exit || check.IP != pick.IP {
		reason = "stale"
		s.selected = geoSample{}
		return g.set(home, false)
	}
	if e := g.set(home, true); e != nil {
		return e
	}
	s.selected = pick
	return nil
}

func (p *PersistentBackend) superviseGeo(store *state.Store, loop *gateLoop, g groupGate, r state.Record, obs observer, now time.Time) error {
	s := loop.geo
	fresh := s == nil || s.pid != obs.PID || s.generation != obs.Generation || s.sequence != r.Sequence
	if fresh {
		s.discard("policy")
		s = &geoState{history: loadGeoHistory(p.work, g.id), pid: obs.PID, generation: obs.Generation, sequence: r.Sequence}
		s.rotate()
		loop.geo = s
	}
	if g.geo.Main && store.Revoked(s.generation) {
		if s.selected.Exit != "" || s.scan != nil || fresh {
			s.scan = nil
			s.selected = geoSample{}
			s.samples = nil
			s.lease = nil
			s.rotate()
			s.dirty = true
		}
		if !s.dirty {
			return nil
		}
		return store.WithRecord(func(current state.Record) error {
			if current.Pending != nil || current.Active != s.generation {
				return nil
			}
			if e := g.set(filepath.Join(p.work, s.generation), false); e != nil {
				return e
			}
			s.dirty = false
			return nil
		})
	}
	s.dirty = s.dirty || fresh
	select {
	case samples := <-s.scan:
		now = s.receiveRound(g, samples, now)
	default:
	}
	if s.scan == nil && !now.Before(s.next) {
		s.launchRound(g, now)
	}
	expired := s.lease != nil && (!now.Before(s.lease.Until) || s.guardLost())
	stale := s.selected.Exit != "" && now.Sub(s.selected.Checked) >= geoFresh
	if !s.dirty && !expired && !stale {
		return nil
	}
	return store.WithRecord(func(current state.Record) error {
		if current.Pending != nil || !current.Enabled || current.Active != s.generation || current.Sequence != s.sequence || p.generationPID(s.generation) != s.pid {
			return nil
		}
		if g.geo.Main && store.Revoked(s.generation) {
			return g.set(filepath.Join(p.work, s.generation), false)
		}
		if e := s.apply(g, filepath.Join(p.work, s.generation), time.Now(), fresh || expired); e != nil {
			loop.invalidate()
			_ = p.Hold()
			return e
		}
		s.dirty = false
		if s.selected.Exit == "" {
			s.next = now.Add(3 * time.Second)
			if s.failover.confirming && s.scan == nil {
				s.launchRound(g, now)
			}
		}
		return nil
	})
}

func (s *geoState) receiveRound(g groupGate, samples []geoSample, now time.Time) time.Time {
	// Even a brief failure or address change invalidates an outstanding
	// confirmation, including when the previous address comes back.
	if !slices.EqualFunc(s.samples, samples, func(a, b geoSample) bool {
		return a.Exit == b.Exit && a.IP == b.IP && a.Country == b.Country && a.UDP == b.UDP
	}) {
		s.rotate()
	}
	s.history.count(samples)
	s.samples = samples
	s.scan = nil
	s.next = now.Add(12 * time.Second)
	if g.geo.Strategy != "" {
		// The tick can precede the completion of an asynchronous probe.
		// Sample validity must use the time of receipt, not tick start.
		now = time.Now()
		s.acceptRound(g, samples, now)
	}
	s.dirty = true
	return now
}
