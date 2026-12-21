package lab

import (
	"fmt"

	"warren/core/routing"
)

// Resolve cases in memory against one validated profile. Keep the queried
// hosts, addresses and credential material out of argv, logs and replies.
type splitMatrix struct {
	Version  int         `json:"version"`
	Expected string      `json:"expected_candidate_hash"`
	Cases    []splitCase `json:"cases"`
}

type splitCase struct {
	Query  routing.Query `json:"query"`
	State  string        `json:"state"`
	Action string        `json:"action,omitempty"`
	Group  string        `json:"group_ref,omitempty"`
	Rule   string        `json:"rule_id,omitempty"`
}

func (s *Split) CheckMatrix(path string) (map[string]any, error) {
	raw, err := privateFile(path, routing.MaxModelBytes)
	if err != nil {
		return nil, err
	}
	var m splitMatrix
	if routing.DecodeObject(raw, &m) != nil || m.Version != 1 || len(m.Cases) == 0 {
		return nil, failure(2, "нужна непустая матрица версии 1")
	}
	if m.Expected != s.plan.CandidateHash {
		return nil, failure(3, "матрица относится к другому профилю")
	}
	counts := map[string]int{}
	for i, c := range m.Cases {
		got, err := s.prepared.Explain(c.Query)
		if err != nil {
			return nil, failure(2, fmt.Sprintf("некорректный запрос в строке матрицы %d", i+1))
		}
		if c.State != got.State || c.Action != got.Action || c.Group != got.GroupRef || c.Rule != "" && c.Rule != got.RuleID {
			return nil, failure(3, fmt.Sprintf("решение в строке матрицы %d не совпало с ожидаемым", i+1))
		}
		key := got.State
		if got.State == "matched" {
			key = got.Action
			if got.Action == "route" {
				key = "route:" + got.GroupRef
			}
		}
		counts[key]++
	}
	return map[string]any{"candidate_hash": s.plan.CandidateHash, "passed": len(m.Cases), "decisions": counts, "basis": "desired-model-only", "ready_to_apply": false}, nil
}
