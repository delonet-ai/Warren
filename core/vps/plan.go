package vps

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"

	"warren/core/routing"
)

// Plan describes server preparation only. A candidate is never an admission
// decision or a router transaction, even when every slot already matches.
type Plan struct {
	Mode         string       `json:"mode"`
	ReadyToApply bool         `json:"ready_to_apply"`
	Revision     uint64       `json:"inventory_revision"`
	Digest       string       `json:"digest"`
	Dependencies []Dependency `json:"dependencies"`
	Unmanaged    []string     `json:"unmanaged_endpoints"`
	Reserves     []Reserve    `json:"reserves"`
	Steps        []Step       `json:"steps"`
}

type Dependency struct {
	Binding  string `json:"binding_id"`
	Group    string `json:"group_id"`
	Endpoint string `json:"endpoint_id"`
	Path     string `json:"path_id"`
	Revision uint64 `json:"path_revision"`
	Kind     string `json:"kind"`
	Entry    string `json:"entry_node_id,omitempty"`
	Exit     string `json:"exit_id"`
	Target   string `json:"exit_node_id"`
}

type Step struct {
	Node    string `json:"node_id"`
	Binding string `json:"binding_id"`
	Action  string `json:"action"`
	Version string `json:"version"`
	Effect  string `json:"effect"`
}

func digest(values ...any) string {
	// Only fixed JSON value types from this package and the routing model.
	raw, err := json.Marshal(values)
	if err != nil {
		panic("invalid internal plan type")
	}
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])
}

type slot struct{ node, binding string }
type observations map[slot]Resource

func observed(inv Inventory, c *catalog) (observations, error) {
	out := observations{}
	for _, r := range inv.Resources {
		key := slot{r.Node, r.Binding}
		if !idPattern.MatchString(r.Binding) || c.nodes[r.Node].ID == "" || out[key].Node != "" || !versionPattern.MatchString(r.Version) {
			return nil, invalid("Дублирующееся или неполное наблюдение ресурса VPS.")
		}
		out[key] = r
	}
	return out, nil
}

func Build(inv Inventory, m routing.Model) (Plan, error) {
	c, err := inv.validate(m)
	if err != nil {
		return Plan{}, err
	}
	facts, err := observed(inv, c)
	if err != nil {
		return Plan{}, err
	}
	inv = inv.normalized()
	plan := Plan{Mode: "offline", Revision: inv.Revision, Reserves: inv.Reserves, Steps: []Step{}, Dependencies: []Dependency{}, Unmanaged: inv.Unmanaged}
	onDemand := map[string]bool{}
	for _, r := range inv.Reserves {
		onDemand[r.Backup] = r.Preparation == "on_demand"
	}

	for _, b := range inv.Bindings {
		p := c.paths[b.Path]
		target := c.exits[p.Exit].Node

		plan.Dependencies = append(plan.Dependencies, Dependency{Binding: b.ID, Group: b.Role, Endpoint: b.Endpoint, Path: p.ID, Revision: p.Revision, Kind: p.Kind, Entry: p.Entry, Exit: p.Exit, Target: target})
		// A change of peer or credential revision invalidates both sides. No
		// secret contents, runtime measurements or unrelated group enter this ID.
		assignment := digest("vps-assignment-v1", b, p, c.endpoints[b.Endpoint], c.nodes[target], c.nodes[p.Entry])
		add := func(node, action string) {
			plan.Steps = append(plan.Steps, Step{Node: node, Binding: b.ID, Action: action, Version: digest(assignment, node, action), Effect: "create"})
		}
		// Receiver before initiator, independently for each role.
		switch p.Kind {
		case "direct":
			add(target, "direct_inbound")
		case "hop":
			add(target, "hop_receiver")
			add(p.Entry, "hop_sender")
		case "reverse":
			add(p.Entry, "reverse_receiver")
			if onDemand[b.ID] {
				add(target, "prepare_on_demand")
			} else {
				add(target, "reverse_initiator")
			}
		}
	}
	for i, s := range plan.Steps {
		if r, ok := facts[slot{s.Node, s.Binding}]; ok {
			if !r.Managed || r.Version != s.Version {
				return Plan{}, conflict("Ресурс занят или изменён. Нужна сверка владельца и версии.")
			}
			plan.Steps[i].Effect = "keep"
		}
	}
	plan.Digest = digest("vps-plan-v1", routing.CompilerVersion, routing.ModelHash(m), inv, plan.Steps)
	return plan, nil
}
