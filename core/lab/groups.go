package lab

import "warren/core/routing"

// The editor envelope is versioned separately from the v1 routing file.
// Queries and addresses never appear in the response.
type groupRequest struct {
	Version  int                  `json:"version"`
	Expected string               `json:"expected_candidate_hash"`
	Changes  routing.GroupChanges `json:"changes"`
	Queries  []routing.Query      `json:"queries,omitempty"`
}

type groupComparison struct {
	Before routing.Decision `json:"before"`
	After  routing.Decision `json:"after"`
}

func (s *Split) groupDraft() (routing.GroupDraft, error) {
	b := s.binding
	ips, err := b.expectedExits()
	if err != nil {
		return routing.GroupDraft{}, err
	}
	allowed := map[string][]string{b.ProbeGroup: ips}
	if b.PriorityGroup != "" {
		allowed[b.PriorityGroup] = b.PriorityIPv4s
	}
	return routing.NewGroupDraft(s.prepared, b.ProbeGroup, b.PriorityGroup, allowed, s.channels)
}

// PreviewGroups uses the same normalized rules and in-memory snapshots as
// split check. No model, bundle or controller handle is returned to callers.
func (s *Split) PreviewGroups(path string) (map[string]any, error) {
	before, err := s.groupDraft()
	if err != nil {
		return nil, err
	}
	result := map[string]any{"version": 2, "candidate_hash": s.plan.CandidateHash, "basis": "desired-model-only", "ready_to_apply": false, "groups": before.Groups()}
	if path == "" {
		return result, nil
	}
	raw, err := privateFile(path, routing.MaxModelBytes)
	if err != nil {
		return nil, err
	}
	var req groupRequest
	if routing.DecodeObject(raw, &req) != nil || req.Version != 2 || len(req.Queries) > 128 {
		return nil, failure(2, "нужен проект групп версии 2 и не более 128 проверок")
	}
	if req.Expected != s.plan.CandidateHash {
		return nil, failure(3, "проект относится к другому профилю или снимку списков")
	}
	after, err := before.Edit(req.Changes)
	if err != nil {
		return nil, err
	}
	checks := make([]groupComparison, 0, len(req.Queries))
	for _, q := range req.Queries {
		a, e := before.Explain(q)
		if e != nil {
			return nil, e
		}
		b, e := after.Explain(q)
		if e != nil {
			return nil, e
		}
		checks = append(checks, groupComparison{a, b})
	}
	result["proposed_groups"] = after.Groups()
	result["decisions"] = checks
	return result, nil
}
