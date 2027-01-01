package remote

import (
	"encoding/json"
	"path/filepath"
	"time"
)

type snapshot struct {
	Binding string            `json:"binding"`
	Facts   Facts             `json:"facts"`
	Files   map[string][]byte `json:"files"`
}

func (m *manager) snapshot(r reply) (string, error) {
	expected := map[string]bool{"panel": r.Facts.PanelDB, "bridge": r.Facts.BridgeConfig, "xray": r.Facts.Standalone, "managed": r.Facts.State == "owned", "unit": r.Facts.State == "owned"}
	for name, needed := range expected {
		if needed && len(r.Files[name]) == 0 {
			return "", errBackup
		}
	}
	for name := range r.Files {
		if _, ok := expected[name]; !ok {
			return "", errBackup
		}
	}
	if r.Facts.State == "owned" && digest(r.Files["unit"]) != unitPin {
		return "", errBackup
	}
	data, e := json.Marshal(snapshot{m.binding, r.Facts, r.Files})
	if e != nil || len(data) > maxReply {
		return "", errBackup
	}
	id := digest(data)
	return id, m.store("backup-"+id+".json", data)
}
func (m *manager) restore(p *Operation) ([]byte, error) {
	if len(p.Backup) != 64 || !idPattern.MatchString(p.Backup[:32]) || !idPattern.MatchString(p.Backup[32:]) {
		return nil, errBackup
	}
	data, e := read(filepath.Join(m.home, "backup-"+p.Backup+".json"), maxReply)
	var snap snapshot
	if e != nil || digest(data) != p.Backup || json.Unmarshal(data, &snap) != nil || snap.Binding != m.binding || snap.Facts.stable() != p.Before.stable() {
		return nil, errBackup
	}
	if p.Before.Port != 0 && (len(snap.Files["managed"]) == 0 || digest(snap.Files["unit"]) != unitPin) {
		return nil, errBackup
	}
	return snap.Files["managed"], nil
}

func (m *manager) execute(action string, p *Operation) error {
	j := &m.log
	if !p.Before.ready() || p.Port < 1024 || p.Port > 65535 || p.Port == p.Before.Port {
		return errStore
	}
	q := request{Node: m.dst.Node, Owner: j.Owner, Op: "inspect", Old: p.Before.Port, Port: p.Port, Arch: p.Before.Arch, Release: p.Before.Release, OS: p.Before.OS}
	switch p.State {
	case "prepared":
		age := time.Now().Unix() - p.Created
		if action != "apply" || j.Pending != "" || j.Revision != p.Revision || j.Head != p.Previous || age < 0 || age > 600 {
			return errStale
		}
		q.Op = "backup"
	case "applied":
		if j.Head != p.ID || j.Pending != "" {
			return errStale
		}
		if action == "rollback" {
			q.Old, q.Port = q.Port, q.Old
		}
	case "rolled_back":
		if action == "rollback" {
			return nil
		}
		return errStale
	case "applying", "rolling_back":
		if action != "resume" || j.Pending != p.ID {
			return errStale
		}
		q.Resume = true
		if p.State == "rolling_back" {
			q.Old, q.Port = q.Port, q.Old
		}
	default:
		return errStale
	}
	r, e := m.call(q, nil)
	if e != nil {
		return e
	}
	f := r.Facts
	if f.OS != q.OS || f.Release != q.Release || f.Arch != q.Arch || f.State == "foreign" {
		return errConflict
	}
	if p.State == "applied" && action != "rollback" {
		if !f.at(p.Port) {
			return errConflict
		}
		return nil
	}
	if p.State == "prepared" {
		if !f.ready() || f.stable() != p.Before.stable() {
			return errConflict
		}
		p.Backup, e = m.snapshot(r)
		if e != nil {
			return e
		}
	}
	restore, e := m.restore(p)
	if e != nil {
		return e
	}
	undo := action == "rollback" || p.State == "rolling_back"
	if undo {
		q.Restore = restore
	}
	if !q.Resume && !f.at(q.Old) {
		return errConflict
	}
	if !f.at(q.Port) {
		if f.Port != q.Old && !(q.Resume && f.State == "partial" && f.Port == q.Port) {
			return errConflict
		}
		if q.Port != 0 && (f.Busy || f.RAM < 160 || f.Free < 192) {
			return errConflict
		}
		if !undo && f.at(q.Old) && !f.ready() {
			return errConflict
		}
		var archive []byte
		if f.State == "absent" {
			if q.Old != 0 {
				return errConflict
			}
			archive, e = m.archive(q.Arch)
			if e != nil {
				return e
			}
		}
		// Persist the intent before the first mutating SSH call. An uncertain
		// outcome is never converted to failure, success or an automatic retry.
		if !q.Resume {
			j.Pending = p.ID
			p.State = "applying"
			if undo {
				p.State = "rolling_back"
			}
			if e = m.save(); e != nil {
				return e
			}
		}
		q.Op = "change"
		after, e := m.call(q, archive)
		if e != nil {
			return e
		}
		if !after.Facts.at(q.Port) || after.Facts.OS != q.OS || after.Facts.Release != q.Release || after.Facts.Arch != q.Arch {
			return errConflict
		}
	}
	j.Pending = ""
	j.Revision++
	if undo {
		p.State = "rolled_back"
		j.Head = p.Previous
	} else {
		p.State = "applied"
		j.Head = p.ID
	}
	return m.save()
}
