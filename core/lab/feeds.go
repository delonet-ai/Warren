package lab

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"warren/core/routing"
	"warren/core/state"
)

type feedAction struct {
	Op     string `json:"op"`
	ID     string `json:"id"`
	Source string `json:"source,omitempty"`
	URL    string `json:"url,omitempty"`
	Hours  int    `json:"hours,omitempty"`
	Via    string `json:"via,omitempty"`
	Phase  string `json:"phase,omitempty"`
}
type feedDelta struct {
	Added   int      `json:"added"`
	Removed int      `json:"removed"`
	Samples []string `json:"samples,omitempty"`
}

func (f subscription) owns(id string) bool {
	for _, p := range f.parts() {
		if id == f.ID+p.suffix {
			return true
		}
	}
	return false
}
func (ed *editor) feedRequest(a feedAction) (subscription, error) {
	var old subscription
	for _, f := range ed.feeds {
		if f.ID == a.ID {
			old = f
		}
	}
	switch a.Op {
	case "add":
		if old.ID != "" || len(ed.feeds) >= 16 {
			return old, panelError("Имя занято или достигнут предел 16 подписок")
		}
		old = subscription{ID: a.ID, Source: a.Source, URL: a.URL, Hours: a.Hours, Via: a.Via, Phase: a.Phase}
		for _, part := range old.parts() {
			if _, exists := ed.contents[a.ID+part.suffix]; exists {
				return old, panelError("Укажите другое имя. Существующий список сохранён")
			}
		}
	case "settings":
		old.Hours, old.Via, old.Phase = a.Hours, a.Via, a.Phase
	case "refresh", "detach", "remove", "restore":
	default:
		return old, panelError("Неизвестное действие с подпиской")
	}
	if !old.valid() || old.Phase == "priority" && ed.binding.PriorityGroup == "" {
		return old, panelError("Проверьте источник, канал загрузки и выбранную группу")
	}
	return old, nil
}
func (d *feedDelta) compare(id string, old, rows []string) {
	changes := func(a, b []string, sign string) int {
		known := make(map[string]bool, len(a))
		for _, v := range a {
			known[v] = true
		}
		n := 0
		for _, v := range b {
			if !known[v] {
				n++
				if len(d.Samples) < 10 {
					d.Samples = append(d.Samples, sign+" "+id+" · "+v)
				}
			}
		}
		return n
	}
	d.Added += changes(old, rows, "+")
	d.Removed += changes(rows, old, "−")
}

// A multi-part source is edited in one disposable editor. Only a successful
// build can enter the generation store, with all components and their rules.
func (ed *editor) changeFeed(op string, f subscription, rows feedRows) (*feedDelta, error) {
	d := new(feedDelta)
	index := slices.IndexFunc(ed.feeds, func(x subscription) bool { return x.ID == f.ID })
	if op == "detach" || op == "remove" {
		ed.feeds = slices.Delete(ed.feeds, index, index+1)
		if op == "detach" {
			return d, nil
		}
	}
	for _, part := range f.parts() {
		id := f.ID + part.suffix
		old := ed.contents[id]
		if op != "add" && len(old) == 0 {
			return nil, panelError("Состав подписки изменился")
		}
		if op == "remove" {
			d.compare(id, old, nil)
			if err := ed.lists([]PanelList{{ID: id, Operation: "delete"}}); err != nil {
				return nil, err
			}
			delete(ed.contents, id)
			continue
		}
		if op == "settings" {
			if ed.feeds[index].Phase == f.Phase {
				continue
			}
			if err := ed.moveList(id, f.Phase); err != nil {
				return nil, err
			}
			continue
		}
		values := rows[id]
		if len(values) == 0 {
			return nil, panelError("Подписка получена не полностью")
		}
		d.compare(id, old, values)
		c := PanelList{ID: id, Operation: "replace", Text: strings.Join(values, "\n")}
		if op == "add" {
			c.Operation, c.Phase, c.Kind = "create", f.Phase, part.kind
		}
		if err := ed.lists([]PanelList{c}); err != nil {
			return nil, err
		}
	}
	if op == "add" {
		ed.feeds = append(ed.feeds, f)
	} else if op != "remove" {
		ed.feeds[index] = f
	}
	return d, nil
}

func (ed *editor) moveList(id, phase string) error {
	group := ed.binding.ProbeGroup
	if phase == "priority" {
		group = ed.binding.PriorityGroup
	}
	if group == "" || phase != "priority" && phase != "normal" {
		return panelError("Выберите доступную группу")
	}
	rules, err := routing.ReassignLists(ed.model, ed.binding.ProbeGroup, []routing.Assignment{{ListRef: id, GroupRef: group}})
	if err != nil {
		return err
	}
	ed.model.Rules = rules
	return nil
}

type feedSnapshot struct {
	Updated int64
	Rows    feedRows
}

// Pin exactly the bytes previewed by this session. Consent is still tied
// to the normalized candidate and private policy by review().
func feedPreview(dir, session, token string, f subscription, now time.Time, download feedFetch) (feedSnapshot, error) {
	var snap feedSnapshot
	if e := os.Mkdir(dir, 0700); e != nil && !os.IsExist(e) {
		return snap, e
	}
	if e := privateDir(dir); e != nil {
		return snap, e
	}
	file := filepath.Join(dir, fmt.Sprintf("feed-%x", sha256.Sum256([]byte(session))))
	if token != "" {
		b, e := privateFile(file, 4<<20)
		if e != nil || json.Unmarshal(b, &snap) != nil || snap.Updated > now.Unix() || now.Unix()-snap.Updated > 300 {
			return snap, panelError("Истёк срок снимка. Повторите проверку")
		}
		return snap, nil
	}
	rows, e := downloadFeed(context.Background(), f, now, download)
	if e != nil {
		return snap, e
	}
	snap = feedSnapshot{now.Unix(), rows}
	b, e := json.Marshal(snap)
	if e != nil || len(b) > 4<<20 {
		return snap, panelError("Снимок подписки слишком большой")
	}
	return snap, atomicPrivate(file, b)
}

func (ed *editor) panelFeed(s *state.Store, r state.Record, root, session, token string, a feedAction) (*feedDelta, error) {
	f, e := ed.feedRequest(a)
	if e != nil {
		return nil, e
	}
	var rows feedRows
	switch a.Op {
	case "add", "refresh":
		if f.Via == "general" && r.Active == "" {
			return nil, panelError("Сначала активируйте общий выход или выберите WAN")
		}
		snap, err := feedPreview(panelRuntime, session, token, f, time.Now(), feedClient(ed.model.Settings.DNS.Bootstrap))
		if err != nil {
			return nil, err
		}
		f.Updated, rows = snap.Updated, snap.Rows
	case "restore":
		if r.Previous == "" {
			return nil, panelError("Нет предыдущей версии")
		}
		prev := r
		prev.Active = r.Previous
		raw, err := state.ExitPolicy(root, prev.Active, r.Installation)
		var cfg exitPolicy
		if err != nil || routing.DecodeObject(raw, &cfg) != nil {
			return nil, panelError("В предыдущей версии нет подписки")
		}
		i := slices.IndexFunc(cfg.Feeds, func(x subscription) bool { return x.ID == f.ID && x.Source == f.Source && x.URL == f.URL })
		if i < 0 {
			return nil, panelError("В предыдущей версии нет этой подписки")
		}
		_, prepared, _, err := s.PanelPlan(prev, true)
		if err != nil {
			return nil, err
		}
		f.Updated, f.Hours = cfg.Feeds[i].Updated, 0
		rows = feedRows{}
		for _, p := range f.parts() {
			rows[f.ID+p.suffix] = prepared.Entries(f.ID + p.suffix)
		}
	}
	return ed.changeFeed(a.Op, f, rows)
}
