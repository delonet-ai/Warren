package remote

import (
	"regexp"
	"warren/core/lab"
	"warren/core/state"
)

// The TLS target is the pair's own loopback origin. Rotation never
// changes the target to a remote host or accepts an arbitrary URL.
var originName = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?([.][a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?)*[.][a-z]{2,63}$`)

func validOrigin(v string) bool { return len(v) <= 253 && originName.MatchString(v) }
func (p *hopPlan) serverName() string {
	if p.SNI != "" {
		return p.SNI
	}
	return hopSNI
}
func (p *hopPlan) routeID() string {
	if p.Root != "" {
		return p.Root
	}
	return p.ID
}
func (p *hopPlan) baseline() string {
	if p.Sealed {
		return p.Original
	}
	return p.Base
}
func (p *hopPlan) validRotation() bool {
	if p.Parent == "" {
		return p.SNI == "" && p.Root == "" && p.Original == "" && !p.Sealed
	}
	return p.Persistent && validOrigin(p.SNI) && idPattern.MatchString(p.Root) && idPattern.MatchString(p.Parent) && idPattern.MatchString(p.Original) && p.Parent != p.ID
}
func (p *hopPlan) mayRotate(r state.Record, port int, name string) bool {
	return p.Persistent && p.Phase == "active" && (p.Parent == "" || p.Sealed) && p.Generation != "" && r.Active == p.Generation && r.Desired == p.Generation && r.Previous == p.baseline() && validOrigin(name) && (port >= p.Port+5 || port+5 <= p.Port)
}
func (h *hopController) parent() (*hopController, error) {
	p := h.p
	old := &hopController{home: h.home, m: h.m, e: h.e}
	if !idPattern.MatchString(p.Parent) || old.load(p.Parent) != nil || old.p.routeID() != p.Root || old.p.baseline() != p.Original || old.p.Generation != p.Base && old.p.Generation != p.Restored {
		return nil, errStale
	}
	return old, nil
}
func (h *hopController) restoreParent() error {
	p := &h.p
	old, e := h.parent()
	if e != nil || old.p.Phase != "active" {
		return errStale
	}
	s, e := state.Open(lab.PersistentRoot)
	if e != nil {
		return e
	}
	if e = s.FinishRotation(p.Restored, p.Generation, p.Original); e != nil {
		return e
	}
	old.p.Generation = p.Restored
	return old.save("active")
}

// Stop only owned resources, recording each acknowledgement independently.
// Losing one SSH connection must not leave the other side running.
func (h *hopController) stopBoth(done string) error {
	p := &h.p
	for _, entry := range []bool{true, false} {
		flag := &p.EntryGone
		if !entry {
			flag = &p.ExitGone
		}
		if *flag {
			continue
		}
		if _, e := h.node(entry, "stop"); e == nil {
			*flag = true
			if e = h.save(p.Phase); e != nil {
				return e
			}
		}
	}
	if !p.EntryGone || !p.ExitGone {
		return errService
	}
	return h.save(done)
}
func (h *hopController) finalize() error {
	p := &h.p
	if p.Sealed && p.Phase == "active" {
		return nil
	}
	if p.Phase != "active" && p.Phase != "finalizing" {
		return errStale
	}
	old, e := h.parent()
	if e != nil {
		return e
	}
	if p.Phase == "active" {
		if old.p.Phase != "active" || h.health().Condition != "ready" {
			return errStale
		}
		if e = h.live(); e != nil {
			return e
		}
		if e = h.save("finalizing"); e != nil {
			return e
		}
	}
	s, e := state.Open(lab.PersistentRoot)
	if e != nil {
		return e
	}
	if e = s.FinishRotation(p.Generation, p.Base, p.Original); e != nil {
		return e
	}
	if e = lab.HopUnused(old.p.EntryIP, old.p.Port); e != nil {
		return e
	}
	if old.p.Phase != "removed" {
		if e = old.save("retiring"); e != nil {
			return e
		}
		if e = old.stopBoth("removed"); e != nil {
			return e
		}
	}
	p.Sealed = true
	return h.save("active")
}
func (h *hopController) revoke() error {
	p := &h.p
	if p.Phase == "revoked" {
		return nil
	}
	if !p.Persistent {
		return errStale
	}
	switch p.Phase {
	case "active", "paused", "revoking", "published", "verified":
	default:
		return errStale
	}
	if p.Generation != "" {
		r, e := lab.HopRecord()
		if e != nil || r.Active != p.Generation || r.Desired != r.Active {
			return errStale
		}
	}
	if p.Generation != "" {
		if p.Reverse == nil {
			return errStale
		}
		if e := lab.HopQuarantine(p.Generation); e != nil {
			return e
		}
	}
	if e := h.save("revoking"); e != nil {
		return e
	}
	return h.stopBoth("revoked")
}
