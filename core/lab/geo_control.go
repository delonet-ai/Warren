package lab

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"time"

	"warren/core/routing"
	"warren/core/state"
)

type geoRequest struct {
	Sequence uint64     `json:"sequence"`
	Action   *geoAction `json:"geo_action,omitempty"`
}
type geoReport struct {
	Since          *time.Time       `json:"since,omitempty"`
	Checking       string           `json:"checking,omitempty"`
	Control        string           `json:"control,omitempty"`
	Countdown      int              `json:"countdown,omitempty"`
	Rating         map[string]int64 `json:"rating,omitempty"`
	Nonce          string           `json:"nonce"`
	History        []geoEvent       `json:"history,omitempty"`
	Counters       geoCounters      `json:"counters"`
	HistoryUnsaved bool             `json:"history_unsaved,omitempty"`
	Samples        []geoSample      `json:"samples"`
	Active         string           `json:"active,omitempty"`
	Temporary      string           `json:"temporary,omitempty"`
	Remaining      int              `json:"remaining,omitempty"`
}
type geoReply struct {
	Groups map[string]geoReport `json:"groups"`
	Error  string               `json:"error,omitempty"`
}
type geoCommand struct {
	ctx     context.Context
	request geoRequest
	reply   chan geoReply
}

// Serialize actions and observations on the supervisor loop. No network API
// and no persistent ticket file that could be replayed after a restart.
func (p *PersistentBackend) geoServer(commands chan<- geoCommand) (*http.Server, error) {
	path := filepath.Join(p.work, "geo.sock")
	if e := os.Remove(path); e != nil && !os.IsNotExist(e) {
		return nil, e
	}
	ln, e := net.Listen("unix", path)
	if e != nil {
		return nil, e
	}
	if e = os.Chmod(path, 0600); e != nil {
		ln.Close()
		return nil, e
	}
	srv := &http.Server{ReadTimeout: 2 * time.Second, WriteTimeout: 7 * time.Second, IdleTimeout: time.Second, MaxHeaderBytes: 4096}
	srv.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		data, e := io.ReadAll(http.MaxBytesReader(w, r.Body, 2048))
		var req geoRequest
		if e != nil || r.Method != "POST" || r.URL.Path != "/geo" || routing.DecodeObject(data, &req) != nil {
			w.WriteHeader(400)
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), 6*time.Second)
		defer cancel()
		cmd := geoCommand{ctx, req, make(chan geoReply, 1)}
		select {
		case commands <- cmd:
		case <-ctx.Done():
			return
		}
		select {
		case resp := <-cmd.reply:
			_ = json.NewEncoder(w).Encode(resp)
		case <-ctx.Done():
		}
	})
	go srv.Serve(ln)
	return srv, nil
}

func (p *PersistentBackend) handleGeo(store *state.Store, loop *supervisorState, cmd geoCommand) geoReply {
	unavailable := geoReply{Error: "Группа недоступна. Обновите проверку"}
	out := geoReply{Groups: map[string]geoReport{}}
	a := cmd.request.Action
	err := store.WithRecord(func(r state.Record) error {
		if !loop.initialized || loop.down || !r.Enabled || r.Pending != nil || r.Active == "" || r.Active != loop.generation || r.Sequence != cmd.request.Sequence || loop.pid <= 0 || p.generationPID(r.Active) != loop.pid {
			return panelError("Устаревшая проверка")
		}
		scoped, e := p.forGeneration(r.Active)
		if e != nil {
			return e
		}
		for _, g := range scoped.gates() {
			if g.geo == nil || a != nil && a.Group != g.id {
				continue
			}
			sub := &loop.gateLoop
			if g.name != routing.PriorityGate {
				sub = loop.extra[g.id]
			}
			if sub == nil || sub.geo == nil {
				continue
			}
			s := sub.geo
			if s.sequence != r.Sequence || s.generation != r.Active || s.pid != loop.pid {
				continue
			}
			now := time.Now()
			if a != nil {
				if cmd.ctx.Err() != nil {
					return cmd.ctx.Err()
				}
				if e := s.authorize(g, *a, now); e != nil {
					out.Error = e.Error()
					return nil
				}
				if !a.Revoke {
					if err := s.armGuard(g); err != nil {
						s.lease = nil
						out.Error = err.Error()
						return nil
					}
				}
				if e := s.apply(g, filepath.Join(p.work, r.Active), time.Now(), true); e != nil {
					sub.invalidate()
					_ = p.Hold()
					return e
				}
				if !a.Revoke && s.lease == nil {
					return panelError("Проверка устарела")
				}
			}
			report := geoReport{History: slices.Clone(s.history.events), Counters: s.history.counters, HistoryUnsaved: s.history.unsaved, Nonce: s.nonce, Samples: slices.Clone(s.samples), Active: s.selected.Exit}
			if g.geo.Strategy != "" {
				f := s.failover
				if report.Active != "" {
					report.Since = &f.since
				}
				if f.confirming {
					report.Checking = f.previous
					report.Countdown = max(0, int(f.until.Sub(now).Seconds()+0.99))
				}
				report.Control = f.control
				if g.geo.Strategy == "latency" {
					report.Rating = f.ranking
				}
			}
			for i, v := range report.Samples {
				report.Samples[i].Reason = v.reason(g, now)
			}
			if l := s.lease; l != nil && now.Before(l.Until) {
				report.Temporary = l.Exit
				report.Remaining = int(l.Until.Sub(now).Seconds()) + 1
			}
			out.Groups[g.id] = report
		}
		return nil
	})
	if err != nil || len(out.Groups) == 0 && out.Error == "" {
		return unavailable
	}
	return out
}

func (p *PersistentBackend) geoCall(req geoRequest) (geoReply, error) {
	var reply geoReply
	timeout := time.Second
	if req.Action != nil {
		timeout = 6 * time.Second
	}
	data, code, e := unixJSONLimit(filepath.Join(p.work, "geo.sock"), "POST", "/geo", bytes.NewReader(pretty(req)), timeout, 1<<20)
	if e != nil || code != 200 || json.Unmarshal(data, &reply) != nil {
		return reply, panelError("Нет ответа от службы географии. Обновите проверку")
	}
	if reply.Error != "" {
		return reply, panelError(reply.Error)
	}
	return reply, nil
}

func panelGeoEdit(session, payload, token string, req geoRequest) (map[string]any, error) {
	store, p, e := OpenPersistent(PersistentRoot)
	if e != nil {
		return nil, e
	}
	snap, e := store.Status()
	r := snap.Record
	if e != nil || r.Active == "" || req.Sequence != r.Sequence || !editable(r, p.binding) {
		return nil, ErrPanelState
	}
	key, e := review(panelRuntime, session, token, pretty([]any{r.Installation, r.Active, payload}), time.Now())
	if e != nil {
		return nil, e
	}
	if token == "" {
		return map[string]any{"token": key}, nil
	}
	if _, e = p.geoCall(req); e != nil {
		return nil, e
	}
	return map[string]any{"saved": true}, nil
}
