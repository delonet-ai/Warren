package lab

import (
	"crypto/sha256"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"warren/core/routing"
)

type listImport struct {
	File      string `json:"file"`
	SHA256    string `json:"sha256"`
	Published string `json:"published_at"`
	MaxHours  int    `json:"max_age_hours"`
}
type listChange struct {
	ID     string        `json:"id"`
	Add    []string      `json:"add,omitempty"`
	Remove []string      `json:"remove,omitempty"`
	Import *listImport   `json:"import,omitempty"`
	Delete bool          `json:"delete,omitempty"`
	Create *routing.List `json:"create,omitempty"`
	Rule   *routing.Rule `json:"rule,omitempty"`
}
type selection struct {
	Group  string `json:"group"`
	Member string `json:"member"`
}
type splitChanges struct {
	Version  int                `json:"version"`
	Expected string             `json:"expected_candidate_hash"`
	Lists    []listChange       `json:"lists,omitempty"`
	Exits    []routing.Endpoint `json:"exits,omitempty"`
	Remove   []string           `json:"remove_exits,omitempty"`
	Groups   []routing.Group    `json:"groups,omitempty"`
	Select   []selection        `json:"select,omitempty"`
	Full     *bool              `json:"full_device,omitempty"`
}

func (i listImport) read(dir string) ([]byte, error) {
	stamp, err := time.Parse(time.RFC3339, i.Published)
	age := time.Since(stamp)
	if err != nil || i.MaxHours < 1 || i.MaxHours > 8760 || age < 0 || age > time.Duration(i.MaxHours)*time.Hour {
		return nil, failure(2, "проверьте дату публикации и допустимый возраст списка")
	}
	if filepath.Base(i.File) != i.File || !strings.HasSuffix(i.File, ".txt") {
		return nil, failure(2, "нужен соседний файл .txt")
	}
	b, err := privateFile(filepath.Join(dir, i.File), routing.MaxListBytes)
	if err != nil {
		return nil, err
	}
	if fmt.Sprintf("%x", sha256.Sum256(b)) != i.SHA256 {
		return nil, failure(2, "контрольная сумма списка не совпала")
	}
	return b, nil
}

func (c listChange) data(dir, kind string, entries []string) ([]byte, error) {
	if c.Import != nil {
		if len(c.Add)+len(c.Remove) != 0 {
			return nil, failure(2, "замена несовместима с правкой строк")
		}
		return c.Import.read(dir)
	}
	have := map[string]bool{}
	for _, v := range entries {
		have[v] = true
	}
	touched := map[string]bool{}
	for n, values := range [][]string{c.Remove, c.Add} {
		for _, line := range values {
			v, err := routing.NormalizeEntry(kind, line)
			if err != nil || touched[v] || (n == 0 && !have[v]) {
				return nil, failure(2, "некорректная, повторная или отсутствующая запись списка")
			}
			touched[v] = true
			if n == 0 {
				delete(have, v)
			} else {
				have[v] = true
			}
		}
	}
	result := make([]string, 0, len(have))
	for v := range have {
		result = append(result, v)
	}
	slices.Sort(result)
	return []byte(strings.Join(result, "\n") + "\n"), nil
}

func (s *Split) editLists(m *routing.Model, changes []listChange, dir string, files map[string][]byte) error {
	byID := map[string]listChange{}
	for _, c := range changes {
		if !routingID.MatchString(c.ID) || byID[c.ID].ID != "" {
			return failure(2, "неверный или повторный список")
		}
		exists := slices.ContainsFunc(m.Lists, func(l routing.List) bool { return l.ID == c.ID })
		if c.Delete {
			if !exists || len(c.Add)+len(c.Remove) > 0 || c.Import != nil || c.Create != nil || c.Rule != nil {
				return failure(2, "некорректное удаление списка")
			}
			m.Lists = slices.DeleteFunc(m.Lists, func(l routing.List) bool { return l.ID == c.ID })
			m.Rules = slices.DeleteFunc(m.Rules, func(r routing.Rule) bool { return r.ListRef == c.ID })
		} else if !exists {
			if c.Create == nil || c.Create.ID != c.ID || c.Rule == nil || c.Rule.ListRef != c.ID || c.Create.Owner != "user" || c.Rule.Owner != "user" {
				return failure(2, "новому списку нужны описание и правило пользователя")
			}
			m.Lists = append(m.Lists, *c.Create)
			m.Rules = append(m.Rules, *c.Rule)
		} else if c.Create != nil || c.Rule != nil {
			return failure(2, "список уже существует")
		}
		byID[c.ID] = c
	}
	if err := routing.Validate(*m); err != nil {
		return err
	}
	total := 0
	for _, l := range m.Lists {
		name := "lists/" + l.PathRef
		if _, found := files[name]; found {
			return failure(2, "списки разделяют один файл")
		}
		data, err := byID[l.ID].data(dir, l.Kind, s.prepared.Entries(l.ID))
		if err != nil {
			return err
		}
		total += len(data)
		if len(data) > routing.MaxListBytes || total > routing.MaxTotalListBytes {
			return failure(2, "превышен бюджет списков")
		}
		files[name] = data
	}
	return nil
}

func (c splitChanges) editExits(m *routing.Model, b Binding) error {
	used := map[string]bool{}
	for _, id := range c.Remove {
		n := slices.IndexFunc(m.Endpoints, func(ep routing.Endpoint) bool { return ep.ID == id })
		if n < 0 {
			return failure(2, "нет такого выхода")
		}
		used[id] = true
		m.Endpoints = slices.Delete(m.Endpoints, n, n+1)
		for i, g := range m.Groups {
			m.Groups[i].Members = slices.DeleteFunc(g.Members, func(x string) bool { return x == id })
		}
	}
	for _, ep := range c.Exits {
		if used[ep.ID] || ep.Owner != "user" {
			return failure(2, "повторный или чужой выход")
		}
		used[ep.ID] = true
		n := slices.IndexFunc(m.Endpoints, func(e routing.Endpoint) bool { return e.ID == ep.ID })
		if n < 0 {
			m.Endpoints = append(m.Endpoints, ep)
		} else {
			if m.Endpoints[n].Owner != ep.Owner {
				return failure(2, "смена владельца выхода")
			}
			m.Endpoints[n] = ep
		}
	}
	used = map[string]bool{}
	for _, g := range c.Groups {
		n := slices.IndexFunc(m.Groups, func(x routing.Group) bool { return x.ID == g.ID })
		if n < 0 || used[g.ID] || m.Groups[n].Owner != g.Owner {
			return failure(2, "нельзя заменить группу")
		}
		used[g.ID] = true
		m.Groups[n] = g
	}
	used = map[string]bool{}
	for _, sel := range c.Select {
		n := slices.IndexFunc(m.Groups, func(g routing.Group) bool { return g.ID == sel.Group })
		if n < 0 || used[sel.Group] || m.Groups[n].Mode != "select" {
			return failure(2, "нужна группа с ручным выбором")
		}
		used[sel.Group] = true
		ids := m.Groups[n].Members
		j := slices.Index(ids, sel.Member)
		if j < 0 {
			return failure(2, "выход вне группы")
		}
		copy(ids[1:j+1], ids[:j])
		ids[0] = sel.Member
	}
	if c.Full != nil {
		for _, r := range m.Rules {
			if r.Phase == "device" && (r.ID != "device" || r.Owner != "user") {
				return failure(2, "найдено нестандартное правило устройства")
			}
		}
		m.Rules = slices.DeleteFunc(m.Rules, func(r routing.Rule) bool { return r.Phase == "device" })
		if *c.Full {
			order := 10
			m.Rules = append(m.Rules, routing.Rule{ID: "device", Owner: "user", Phase: "device", Order: &order, SourceCIDRs: b.Sources, Action: "route", GroupRef: b.ProbeGroup})
		}
	}
	return nil
}

// Edit creates a new private profile. Never modify the installed store or the
// original profile, including on failed imports or incomplete credential sets.
func (s *Split) Edit(input, changes, output string) (*Split, error) {
	raw, err := privateFile(changes, routing.MaxModelBytes)
	if err != nil {
		return nil, err
	}
	var c splitChanges
	if routing.DecodeObject(raw, &c) != nil || c.Version != 1 {
		return nil, failure(2, "неверный формат изменений")
	}
	if c.Expected != s.plan.CandidateHash {
		return nil, failure(3, "профиль изменился, повторите split plan")
	}
	m, err := routing.Decode(pretty(s.plan.Model))
	if err != nil {
		return nil, err
	}
	if err = c.editExits(&m, s.binding); err != nil {
		return nil, err
	}
	files := map[string][]byte{}
	if err = s.editLists(&m, c.Lists, filepath.Dir(changes), files); err != nil {
		return nil, err
	}
	files["binding.json"] = pretty(s.binding)
	files["routing.json"] = pretty(m)
	creds, err := routing.ReadCredentials(m, filepath.Join(input, "credentials"))
	if err != nil {
		return nil, err
	}
	for ref, cr := range creds {
		files["credentials/"+ref+".json"] = pretty(cr)
	}
	parent := filepath.Dir(output)
	if _, err = os.Lstat(output); !os.IsNotExist(err) {
		return nil, failure(3, "нужен новый каталог результата")
	}
	tmp, err := os.MkdirTemp(parent, ".edit-")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(tmp)
	dest := filepath.Join(tmp, "profile")
	if err = routing.WriteBundle(dest, files); err != nil {
		return nil, err
	}
	next, err := LoadSplit(dest)
	if err != nil {
		return nil, err
	}
	if err = os.Rename(dest, output); err != nil {
		return nil, err
	}
	if err = syncDirectory(parent); err != nil {
		return nil, err
	}
	return next, nil
}
