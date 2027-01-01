package lab

import (
	"encoding/json"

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
	for _, k := range []string{"dns_ready", "group_gates", "boot_protection_armed", "boot_protection_valid", "guard_present", "engine_ready", "cache_identity_valid", "capture_present", "priority_gate", "runtime_healthy", "observation_valid", "wan_up", "fw4_present", "kernel_flow_offload", "forwarding_fallback_closed"} {
		result[k] = facts[k]
	}
	result["editable"] = editable(r, p.binding)
	result["feeds"] = p.feedStatus()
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
		result["devices"] = append([]routing.DeviceAccess{}, plan.Model.Settings.Devices...)
		split := (&Split{settings: p.settings, plan: plan, binding: p.binding}).Summary()
		for _, key := range []string{"catalog", "interfaces", "managed_sources", "groups", "via", "priority_group", "probe_group", "final_action", "block_ipv6_on_source_interfaces"} {
			result[key] = split[key]
		}
		lists := []any{}
		for _, v := range plan.Snapshots {
			lists = append(lists, map[string]any{"id": v.ID, "kind": v.Kind, "count": v.Count})
		}
		result["lists"] = lists
		rules := []any{}
		for _, v := range plan.Model.Rules {
			rules = append(rules, map[string]any{"id": v.ID, "phase": v.Phase, "list": v.ListRef, "action": v.Action, "group": v.GroupRef, "override_of": v.OverrideOf, "scoped": len(v.SourceCIDRs) > 0})
		}
		result["rules"] = rules
		if q != nil {
			if len(p.binding.Sources) != 1 || len(p.binding.Interfaces) != 1 {
				return nil, failure(2, "нужен один источник")
			}
			src, err := p.binding.exampleSource()
			if err != nil {
				return nil, failure(2, "нужен один адрес")
			}
			q.Source = src
			q.Interface = p.binding.Interfaces[0]
			trace, err := prepared.Inspect(*q)
			if err != nil {
				return nil, err
			}
			trace.Decision.Basis = "generation-model"
			result = map[string]any{"schema": 1, "plan_revision": rev, "decision": trace.Decision, "matches": trace.Matches, "conflict": trace.Conflict, "conditional": trace.Conditional}
		} else if facts["runtime_healthy"] == true && r.Active != "" {
			if slices.ContainsFunc(p.settings, func(cfg routing.GroupSettings) bool { return cfg.Geo != nil }) {
				// Project only the exception flag. IPs, timestamps and nonces stay in the admin RPC.
				if report, err := p.geoCall(geoRequest{Sequence: r.Sequence}); err == nil {
					temporary := map[string]bool{}
					for id, status := range report.Groups {
						temporary[id] = status.Temporary != ""
					}
					result["temporary_groups"] = temporary
				}
			}
			groups := slices.Clone(plan.Model.Groups)
			for i, g := range groups {
				for _, cfg := range p.settings {
					if cfg.ID == g.ID && cfg.Geo != nil {
						groups[i].Members = cfg.Geo.Candidates
					}
				}
			}
			selected := panelSelection(filepath.Join(p.work, r.Active, "run/controller.sock"), groups)
			gates, _ := result["group_gates"].(map[string]string)
			for _, g := range groups {
				if g.Mode == "follow" && gates != nil {
					gates[g.ID] = gates["general"]
					if gates[g.ID] == "" {
						gates[g.ID] = "enabled"
					}
					if id := selected["general"]; id != "" {
						selected[g.ID] = id
					}
				}
				if g.Mode == "vivpn" && gates[g.ID] == "enabled" {
					selected[g.ID] = "ViVPN"
				}
			}
			result["selected"] = selected
		}
	}
	fresh, e := s.Status()
	if e != nil || fresh.Record.Sequence != r.Sequence || fresh.Record.Installation != r.Installation {
		return nil, failure(3, "поколение изменилось")
	}
	return result, nil
}

// Read a bounded snapshot regardless of the group count. Only return
// known member IDs, never arbitrary names or the controller response.
type proxyChoice struct {
	Now string
	All []string
}

func proxySnapshot(socket string) map[string]proxyChoice {
	var reply struct{ Proxies map[string]proxyChoice }
	b, code, e := unixJSONLimit(socket, "GET", "/proxies", nil, time.Second, 4<<20)
	if e != nil || code != 200 || json.Unmarshal(b, &reply) != nil {
		return nil
	}
	return reply.Proxies
}
func panelSelection(socket string, groups []routing.Group) map[string]string {
	out := map[string]string{}
	choices := proxySnapshot(socket)
	for _, g := range groups {
		name := choices["grp-"+g.ID].Now
		if id, ok := strings.CutPrefix(name, "ep-"); ok && slices.Contains(g.Members, id) {
			out[g.ID] = id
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
