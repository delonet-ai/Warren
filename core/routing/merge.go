package routing

import (
	"encoding/hex"
	"slices"
	"strings"
)

type Profile struct {
	SchemaVersion     int        `json:"schema_version"`
	Owner             string     `json:"owner"`
	ExpectedModelHash string     `json:"expected_model_hash"`
	Endpoints         []Endpoint `json:"endpoints"`
	Groups            []Group    `json:"groups"`
	Lists             []List     `json:"lists"`
	Rules             []Rule     `json:"rules"`
}

func DecodeProfile(data []byte) (Profile, error) {
	var p Profile
	if len(data) > MaxModelBytes {
		return p, invalid("profile", "слишком большой профиль")
	}
	if e := strictJSON(data, &p); e != nil {
		return p, invalid("profile", "неверная структура JSON")
	}
	if p.Endpoints == nil || p.Groups == nil || p.Lists == nil || p.Rules == nil {
		return p, invalid("profile", "нужны все массивы объектов")
	}
	return p, nil
}
func mergeItems[T any](old, update []T, owner string, idOf, ownerOf func(T) string) ([]T, error) {
	keep := make([]T, 0, len(old)+len(update))
	other := map[string]bool{}
	for _, v := range old {
		if ownerOf(v) != owner {
			keep = append(keep, v)
			other[idOf(v)] = true
		}
	}
	for _, v := range update {
		if ownerOf(v) != owner {
			return nil, conflict("профиль пытается назначить другого владельца")
		}
		if other[idOf(v)] {
			return nil, conflict("профиль конфликтует с объектом другого владельца")
		}
		keep = append(keep, v)
	}
	return keep, nil
}

// MergeProfile is a pure owned-snapshot merge, not an authorization mechanism.
// It checks an offline model hash; active revisions belong to future apply.
func MergeProfile(base Model, p Profile) (Model, error) {
	if e := Validate(base); e != nil {
		return Model{}, e
	}
	if p.SchemaVersion != 1 || (p.Owner != "profiles" && p.Owner != "import") {
		return Model{}, invalid("profile", "неверная версия или владелец")
	}
	if p.ExpectedModelHash != ModelHash(base) {
		return Model{}, conflict("исходная модель изменилась; нужен новый профиль/план")
	}
	out := normalize(base)
	var e error
	out.Endpoints, e = mergeItems(out.Endpoints, p.Endpoints, p.Owner, func(v Endpoint) string { return v.ID }, func(v Endpoint) string { return v.Owner })
	if e != nil {
		return Model{}, e
	}
	out.Groups, e = mergeItems(out.Groups, p.Groups, p.Owner, func(v Group) string { return v.ID }, func(v Group) string { return v.Owner })
	if e != nil {
		return Model{}, e
	}
	out.Lists, e = mergeItems(out.Lists, p.Lists, p.Owner, func(v List) string { return v.ID }, func(v List) string { return v.Owner })
	if e != nil {
		return Model{}, e
	}
	out.Rules, e = mergeItems(out.Rules, p.Rules, p.Owner, func(v Rule) string { return v.ID }, func(v Rule) string { return v.Owner })
	if e != nil {
		return Model{}, e
	}
	if e = Validate(out); e != nil {
		return Model{}, e
	}
	return normalize(out), nil
}
func planObjects(p Plan) map[string]string {
	out := map[string]string{"settings": hash(jsonBytes(p.Model.Settings))}
	for _, v := range p.Model.Endpoints {
		out["endpoint/"+v.ID] = hash(jsonBytes(v))
	}
	for _, v := range p.Model.Groups {
		out["group/"+v.ID] = hash(jsonBytes(v))
	}
	for _, v := range p.Model.Rules {
		out["rule/"+v.ID] = hash(jsonBytes(v))
	}
	snapshots := map[string]string{}
	for _, s := range p.Snapshots {
		snapshots[s.ID] = s.SHA256
	}
	for _, v := range p.Model.Lists {
		out["list/"+v.ID] = hash(append(jsonBytes(v), []byte(snapshots[v.ID])...))
	}
	return out
}
func Diff(previous *Plan, current Plan) []Change {
	before := map[string]string{}
	if previous != nil {
		before = planObjects(*previous)
	}
	after := planObjects(current)
	changes := []Change{}
	for key, value := range after {
		old, ok := before[key]
		if !ok {
			changes = append(changes, Change{key, "created"})
		} else if old != value {
			changes = append(changes, Change{key, "updated"})
		}
	}
	for key := range before {
		if _, ok := after[key]; !ok {
			changes = append(changes, Change{key, "removed"})
		}
	}
	slices.SortFunc(changes, func(a, b Change) int { return strings.Compare(a.Object, b.Object) })
	return changes
}
func ReadPreviousPlan(data []byte) (Plan, error) {
	var p Plan
	if len(data) > 4*MaxModelBytes {
		return p, invalid("previous", "слишком большой предыдущий план")
	}
	if e := strictJSON(data, &p, "expected_revision"); e != nil {
		return p, invalid("previous", "неверная структура предыдущего плана")
	}
	if p.APIVersion != 1 || p.Mode != "offline" || p.ReadyToApply || p.ExpectedRevision != nil {
		return p, invalid("previous", "ожидался offline plan v1")
	}
	if e := Validate(p.Model); e != nil {
		return p, e
	}
	p.Model = normalize(p.Model)
	if len(p.Snapshots) != len(p.Model.Lists) {
		return p, invalid("previous", "неполные snapshots")
	}
	seen := map[string]bool{}
	for _, s := range p.Snapshots {
		_, hexErr := hex.DecodeString(s.SHA256)
		if !idPattern.MatchString(s.ID) || seen[s.ID] || s.Count < 0 || len(s.SHA256) != 64 || hexErr != nil {
			return p, invalid("previous", "неверный snapshot")
		}
		seen[s.ID] = true
	}
	if p.CompilerVersion != CompilerVersion || p.EngineVersion != EngineVersion {
		return p, invalid("previous", "версия предыдущего компилятора/движка не поддержана")
	}
	snapshots := map[string]Snapshot{}
	for _, s := range p.Snapshots {
		snapshots[s.ID] = s
	}
	for _, l := range p.Model.Lists {
		s, ok := snapshots[l.ID]
		if !ok || s.Kind != l.Kind {
			return p, invalid("previous", "snapshots не соответствуют модели")
		}
	}
	expected := publicPlan(Prepared{nil, p.Model, snapshots})
	if p.CandidateHash != expected.CandidateHash || string(jsonBytes(p.Platform)) != string(jsonBytes(expected.Platform)) || p.CredentialBinding != expected.CredentialBinding {
		return p, invalid("previous", "повреждён candidate_hash")
	}
	return p, nil
}
