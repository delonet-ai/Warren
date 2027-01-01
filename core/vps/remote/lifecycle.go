package remote

import (
	"time"

	"warren/core/lab"
	"warren/core/routing"
)

// Only report allowlisted service facts. No addresses, SSH diagnostics,
// PIDs or connection tuples are part of the management API.
type ServiceHealth struct {
	State   string `json:"state"`
	Reason  string `json:"reason,omitempty"`
	Enabled *bool  `json:"enabled,omitempty"`
}

type PairHealth struct {
	Condition  string        `json:"condition"`
	Entry      ServiceHealth `json:"entry"`
	Exit       ServiceHealth `json:"exit"`
	Registered *bool         `json:"reverse_connected,omitempty"`
}

func serviceHealth(v hopObservation, err error) ServiceHealth {
	if err != nil || v.Enabled == nil || (v.State != "running" && v.State != "stopped") {
		reason := "unconfirmed"
		switch err {
		case errConflict, errStale:
			reason = "conflict"
		case errArtifact:
			reason = "artifact"
		case errService:
			reason = "service"
		case errSSH, errTarget:
			reason = "ssh"
		}
		return ServiceHealth{State: "unknown", Reason: reason}
	}
	return ServiceHealth{State: v.State, Enabled: v.Enabled}
}

func (h *hopController) health() PairHealth {
	m, me := h.node(true, "health")
	e, ee := h.node(false, "health")
	return pairHealth(h.p.Reverse != nil, m, e, me, ee)
}

func pairHealth(reverse bool, m, e hopObservation, me, ee error) PairHealth {
	x := PairHealth{Condition: "unknown", Entry: serviceHealth(m, me), Exit: serviceHealth(e, ee)}
	if x.Entry.Enabled == nil || x.Exit.Enabled == nil {
		return x
	}
	x.Condition = "degraded"
	if m.State == "stopped" && e.State == "stopped" && !*m.Enabled && !*e.Enabled {
		x.Condition = "stopped"
	}
	if reverse {
		registered := connected(m, e)
		x.Registered = &registered
		if !registered {
			return x
		}
	}
	if m.State == "running" && e.State == "running" && *m.Enabled && *e.Enabled {
		x.Condition = "ready"
	}
	return x
}

// A partial stop must never turn into an implicit restart. Both directions
// have an explicit durable intent and can be retried after a lost reply.
func (p *hopPlan) transition(action string) (intent, done string, err error) {
	if !p.Persistent {
		return "", "", errStale
	}
	switch action {
	case "pause":
		// Stop of owned units cannot pause an independent catalog VLESS.
		if p.Generation != "" && p.Paths != nil && p.Paths.Direct != "" {
			return "", "", errStale
		}
		switch p.Phase {
		case "published", "verified", "active", "pausing", "paused":
			return "pausing", "paused", nil
		}
	case "resume":
		if p.Phase == "paused" || p.Phase == "resuming" {
			if p.Generation != "" {
				return "resuming", "active", nil
			}
			return "resuming", "published", nil
		}
	case "recover":
		switch p.Phase {
		case "published", "verified":
			return "recovering", "published", nil
		case "active":
			return "recovering", "active", nil
		case "recovering":
			if p.Generation != "" {
				return "recovering", "active", nil
			}
			return "recovering", "published", nil
		}
	}
	return "", "", errStale
}

func (h *hopController) maintenance(action string) error {
	p := &h.p
	intent, done, err := p.transition(action)
	if err != nil {
		return err
	}
	// Never act on a pair which may have been adopted by another generation.
	if p.Generation == "" {
		if err := p.current(); err != nil {
			return err
		}
	} else {
		r, err := lab.HopRecord()
		if err != nil || r.Active != p.Generation || r.Desired != p.Generation {
			return errStale
		}
	}
	// Validate both owners and systemd units before touching either host.
	before := h.health()
	if before.Condition == "unknown" {
		return &routing.Error{Code: 4, Message: "Изменения не начаты. Проверьте доступ и состояние обоих VPS через hop health."}
	}
	p.Verified = 0
	if err = h.save(intent); err != nil {
		return err
	}
	first := p.Reverse != nil
	op := "recover"
	if action == "pause" {
		first = !first
		op = "pause"
	}
	for _, entry := range []bool{first, !first} {
		if _, err = h.node(entry, op); err != nil {
			return err
		}
	}
	if action == "pause" {
		if h.health().Condition != "stopped" {
			return errService
		}
		return h.save(done)
	}
	if p.Reverse != nil {
		if err = h.waitRegistration(); err != nil {
			return err
		}
	}
	if done == "active" {
		// The supervisor requires two fresh successful rounds after an outage.
		// Wait for it, never open the client gate ourselves.
		if p.Reverse != nil {
			deadline := time.Now().Add(45 * time.Second)
			for {
				if _, err = lab.HopSelected(p.Generation, p.routes()); err == nil {
					break
				}
				if time.Now().After(deadline) {
					return errService
				}
				time.Sleep(time.Second)
			}
		}
		if err = h.live(); err != nil {
			return err
		}
	}
	return h.save(done)
}
