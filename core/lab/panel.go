package lab

import (
	"encoding/json"
	"net/netip"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"warren/core/routing"
	"warren/core/state"
)

// A closed projection for LuCI. Never serialize the internal status, plan,
// socket response, generation identifiers or raw error messages to the browser.
func (p *PersistentBackend) Panel(s *state.Store, q *routing.Query) (map[string]any, error) {
	raw, e := p.RuntimeStatus(s)
	if e != nil {
		return nil, e
	}
	facts := raw.(map[string]any)
	r := facts["recorded_state"].(state.Record)
	id := r.Active
	if id == "" {
		id = r.Desired
	}
	p, e = p.forGeneration(id)
	if e != nil {
		return nil, e
	}
	result := map[string]any{"schema": 1, "enabled": r.Enabled, "revision": r.Revision, "sequence": r.Sequence, "pending": r.Pending != nil, "aligned": r.Active != "" && r.Active == r.Desired, "protection": r.Protection, "engine": PatchedEngineVersion, "core": routing.CompilerVersion, "setup": canStartPanel(r, p.binding)}
	for _, k := range []string{"boot_protection_armed", "boot_protection_valid", "guard_present", "engine_ready", "cache_identity_valid", "capture_present", "priority_gate", "runtime_healthy", "observation_valid", "wan_up", "fw4_present", "kernel_flow_offload", "forwarding_fallback_closed"} {
		result[k] = facts[k]
	}
	result["editable"] = editable(r, p.binding)
	result["staged"] = r.Active != "" && r.Active != r.Desired
	if r.Last != nil {
		result["last"] = r.Last.Result
	}
	if r.Pending != nil {
		result["phase"] = r.Pending.Phase
	}
	result["conflicts"] = len(facts["boot_conflicts"].([]bootConflict))
	plan, prepared, rev, e := s.PanelPlan(r, q != nil)
	if e != nil {
		if q != nil {
			return nil, e
		}
		result["plan_error"] = true
	} else {
		result["plan_revision"] = rev
		split := (&Split{plan: plan, binding: p.binding}).Summary()
		for _, key := range []string{"interfaces", "managed_sources", "groups", "via", "priority_group", "probe_group", "final_action", "block_ipv6_on_source_interfaces"} {
			result[key] = split[key]
		}
		lists := []any{}
		for _, v := range plan.Snapshots {
			lists = append(lists, map[string]any{"id": v.ID, "kind": v.Kind, "count": v.Count})
		}
		result["lists"] = lists
		rules := []any{}
		for _, v := range plan.Model.Rules {
			rules = append(rules, map[string]any{"id": v.ID, "phase": v.Phase, "list": v.ListRef, "action": v.Action, "group": v.GroupRef})
		}
		result["rules"] = rules
		if q != nil {
			if len(p.binding.Sources) != 1 || len(p.binding.Interfaces) != 1 {
				return nil, failure(2, "нужен один источник")
			}
			src, err := netip.ParsePrefix(p.binding.Sources[0])
			if err != nil || src.Bits() != 32 {
				return nil, failure(2, "нужен один адрес")
			}
			q.Source = src.Addr().String()
			q.Interface = p.binding.Interfaces[0]
			decision, err := prepared.Explain(*q)
			if err != nil {
				return nil, err
			}
			decision.Basis = "generation-model"
			result = map[string]any{"schema": 1, "plan_revision": rev, "decision": decision}
		} else if facts["runtime_healthy"] == true && r.Active != "" {
			result["selected"] = panelSelection(filepath.Join(p.work, r.Active, "run/controller.sock"), plan.Model.Groups)
		}
	}
	fresh, e := s.Status()
	if e != nil || fresh.Record.Sequence != r.Sequence || fresh.Record.Installation != r.Installation {
		return nil, failure(3, "поколение изменилось")
	}
	return result, nil
}
func panelSelection(socket string, groups []routing.Group) map[string]string {
	out := map[string]string{}
	for _, g := range groups {
		if len(groups) > 2 {
			break
		}
		b, code, e := unixRequestTimeout(socket, "GET", "/proxies/grp-"+g.ID, 400*time.Millisecond)
		var reply struct{ Now string }
		if e == nil && code == 200 && json.Unmarshal(b, &reply) == nil && strings.HasPrefix(reply.Now, "ep-") && slices.Contains(g.Members, reply.Now[3:]) {
			out[g.ID] = reply.Now[3:]
		}
	}
	return out
}

func canStartPanel(r state.Record, b Binding) bool {
	return b.DeviceIdentity != "" && r.Revision >= 1 && r.Desired != "" && r.Active == "" && r.Previous == "" && r.Pending == nil && ((!r.Enabled && r.Last == nil && r.Protection == "disabled") || (r.Enabled && r.Last != nil && r.Last.Result == "degraded" && r.Protection == "hold"))
}

// An interrupted first launch can be corrected while the client remains guarded.
func (p *PersistentBackend) StartPanel(s *state.Store, seq uint64) error {
	snap, e := s.Status()
	if e != nil || !canStartPanel(snap.Record, p.binding) || seq == 0 || seq != snap.Record.Sequence {
		return failure(3, "план изменился")
	}
	c := state.NewCoordinator(s, p)
	if e = c.ApplyReviewed(snap.Record.Revision, seq, snap.Record.Desired); e != nil {
		return e
	}
	if e = p.EnableBoot(s, snap.Record.Revision); e != nil {
		return e
	}
	if e = c.Reconcile(); e != nil {
		return e
	}
	return StartPersistentSupervisor()
}
