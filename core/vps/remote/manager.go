package remote

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"syscall"
	"time"

	"warren/core/routing"
)

var (
	errStore    = &routing.Error{Code: 4, Message: "Проверьте приватный каталог VPS, права и целостность журнала."}
	errTarget   = &routing.Error{Code: 2, Message: "Проверьте описание узла и привязку ключа SSH."}
	errConflict = &routing.Error{Code: 3, Message: "Изменение запрещено. Проверьте владельца, состояние, версию, порт и ресурсы VPS."}
	errStale    = &routing.Error{Code: 3, Message: "План устарел или операция недоступна. Проверьте состояние и журнал узла."}
	errBackup   = &routing.Error{Code: 4, Message: "Копия неполна, повреждена или превышает допустимый объём."}
	errArtifact = &routing.Error{Code: 3, Message: "Отсутствует проверенный артефакт нужной версии для VPS."}
	errSSH      = &routing.Error{Code: 4, Message: "Нет подтверждения от VPS. Проверьте SSH и ключ хоста. После записи используйте status и resume."}
	errHost     = &routing.Error{Code: 4, Message: "VPS не подтвердил действие. Проверьте состояние службы и журнал операции."}
	factPattern = regexp.MustCompile("^[a-zA-Z0-9_.-]{1,32}$")
	idPattern   = regexp.MustCompile("^[a-f0-9]{32}$")
)

type Facts struct {
	OS           string `json:"os"`
	Release      string `json:"release"`
	Arch         string `json:"arch"`
	Free         int    `json:"free_mib"`
	RAM          int    `json:"ram_mib"`
	XUI          string `json:"xui"`
	Bridge       string `json:"bridge"`
	Xray         string `json:"xray"`
	PanelDB      bool   `json:"panel_db"`
	BridgeConfig bool   `json:"bridge_config"`
	Standalone   bool   `json:"standalone_config"`
	Existing     bool   `json:"existing_xray"`
	State        string `json:"owned_state"`
	Port         int    `json:"owned_port"`
	Busy         bool   `json:"port_busy"`
	Version      string `json:"owned_version"`
}

func (f Facts) valid() bool {
	for _, s := range []string{f.OS, f.Release, f.Arch} {
		if !factPattern.MatchString(s) {
			return false
		}
	}
	for _, s := range []string{f.XUI, f.Bridge, f.Xray} {
		switch s {
		case "active", "inactive", "activating", "deactivating", "failed", "unknown":
		default:
			return false
		}
	}
	switch f.State {
	case "absent", "foreign":
		return f.Port == 0 && f.Version == ""
	case "owned", "partial":
		return f.Port >= 1024 && f.Port <= 65535 && f.Version == "25.12.8"
	}
	return false
}
func (f Facts) ready() bool {
	return f.valid() && (f.State == "owned" || f.State == "absent") &&
		f.OS == "ubuntu" && (f.Release == "22.04" || f.Release == "24.04") && archives[f.Arch] != "" &&
		f.Free >= 192 && f.RAM >= 160 && !f.Busy &&
		f.XUI == "inactive" && f.Bridge == "inactive" && f.Xray == "inactive" &&
		!f.PanelDB && !f.BridgeConfig && !f.Standalone && !f.Existing
}
func (f Facts) at(port int) bool {
	return f.Port == port && (f.State == "owned" || f.State == "absent")
}
func (f Facts) stable() Facts { f.Free = 0; f.RAM = 0; f.Busy = false; return f }

type Operation struct {
	ID       string `json:"operation_id"`
	State    string `json:"state"`
	Created  int64  `json:"created_at"`
	Previous string `json:"previous"`
	Revision int    `json:"revision"`
	Before   Facts  `json:"before"`
	Port     int    `json:"port"`
	Backup   string `json:"backup_id,omitempty"`
}
type journal struct {
	Schema     int         `json:"schema"`
	Binding    string      `json:"binding"`
	Owner      string      `json:"owner"`
	Head       string      `json:"head"`
	Pending    string      `json:"pending"`
	Revision   int         `json:"revision"`
	Operations []Operation `json:"operations"`
}
type Result struct {
	Observed  int64      `json:"observed_at,omitempty"`
	Node      string     `json:"node_id"`
	Facts     *Facts     `json:"facts,omitempty"`
	Operation *Operation `json:"operation,omitempty"`
	Backup    string     `json:"backup_id,omitempty"`
	Files     int        `json:"file_count,omitempty"`
}
type manager struct {
	home    string
	dst     target
	binding string
	call    func(request, []byte) (reply, error)
	archive func(string) ([]byte, error)
	log     journal
}

func randomID() string { var b [16]byte; rand.Read(b[:]); return hex.EncodeToString(b[:]) }

func (m *manager) store(name string, data []byte) error {
	f, e := os.CreateTemp(m.home, ".pending-")
	if e != nil {
		return errStore
	}
	defer os.Remove(f.Name())
	_, e = f.Write(data)
	if e == nil {
		e = f.Sync()
	}
	if f.Close() != nil || e != nil || os.Rename(f.Name(), filepath.Join(m.home, name)) != nil {
		return errStore
	}
	dir, e := os.Open(m.home)
	if e != nil {
		return errStore
	}
	defer dir.Close()
	if dir.Sync() != nil {
		return errStore
	}
	return nil
}
func (m *manager) save() error {
	data, e := json.Marshal(m.log)
	if e != nil || len(data) > routing.MaxModelBytes {
		return errStore
	}
	return m.store("journal.json", data)
}
func (m *manager) load() error {
	path := filepath.Join(m.home, "journal.json")
	if _, e := os.Lstat(path); errors.Is(e, os.ErrNotExist) {
		m.log = journal{Schema: 1, Binding: m.binding, Owner: randomID(), Operations: []Operation{}}
		return nil
	}
	data, e := read(path, routing.MaxModelBytes)
	if e != nil || routing.DecodeObject(data, &m.log) != nil || m.log.Schema != 1 || !idPattern.MatchString(m.log.Owner) {
		return errStore
	}
	if m.log.Binding != m.binding {
		return errStale
	}
	return nil
}

// Run locks a private directory per target for the full read/compare/write cycle.
func Run(home, op, id string, port int) (Result, error) {
	if !filepath.IsAbs(home) || !private(home, true) {
		return Result{}, errStore
	}
	real, e := filepath.EvalSymlinks(home)
	if e != nil || real != home {
		return Result{}, errStore
	}
	dir, e := os.Open(home)
	if e != nil {
		return Result{}, errStore
	}
	defer dir.Close()
	if syscall.Flock(int(dir.Fd()), syscall.LOCK_EX|syscall.LOCK_NB) != nil {
		return Result{}, errStale
	}
	s := transport{home: home}
	if e = s.load(); e != nil {
		return Result{}, e
	}
	m := manager{home: home, dst: s.dst, binding: s.binding, call: s.call, archive: s.archive}
	if e = m.load(); e != nil {
		return Result{}, e
	}
	return m.run(op, id, port)
}
func (m *manager) run(op, id string, port int) (Result, error) {
	out := Result{Node: m.dst.Node}
	q := request{Node: m.dst.Node, Owner: m.log.Owner, Op: op, Port: port}
	switch op {
	case "inspect", "backup", "prepare":
		if op == "prepare" {
			if !m.dst.Managed || m.log.Pending != "" || port < 1024 || port > 65535 {
				return out, errConflict
			}
			q.Op = "inspect"
		}
		r, e := m.call(q, nil)
		if e != nil {
			return out, e
		}
		out.Facts = &r.Facts
		out.Observed = time.Now().Unix()
		if op == "inspect" {
			data, err := json.Marshal(out)
			if err != nil {
				return out, errStore
			}
			return out, m.store("observed.json", data)
		}
		if op == "backup" {
			out.Files = len(r.Files)
			out.Backup, e = m.snapshot(r)
			return out, e
		}
		if !r.Facts.ready() || port == r.Facts.Port || !m.matchesHead(r.Facts) {
			return out, errConflict
		}
		if r.Facts.State == "absent" {
			if _, e = m.archive(r.Facts.Arch); e != nil {
				return out, e
			}
		}
		plan := Operation{ID: randomID(), State: "prepared", Created: time.Now().Unix(), Previous: m.log.Head, Revision: m.log.Revision, Before: r.Facts, Port: port}
		m.log.Operations = append(m.log.Operations, plan)
		out.Operation = &plan
		return out, m.save()
	case "status", "apply", "resume", "rollback":
		if id == "" && op == "status" {
			id = m.log.Pending
		}
		for i := range m.log.Operations {
			p := &m.log.Operations[i]
			if p.ID != id || !idPattern.MatchString(id) {
				continue
			}
			out.Operation = p
			if op == "status" {
				return out, nil
			}
			if !m.dst.Managed {
				return out, errConflict
			}
			return out, m.execute(op, p)
		}
	}
	return out, errStale
}

// Reject an out-of-band reset or an older instance even with a valid owner.
func (m *manager) matchesHead(f Facts) bool {
	if m.log.Head == "" {
		return f.State == "absent"
	}
	for _, op := range m.log.Operations {
		if op.ID == m.log.Head {
			return op.State == "applied" && f.at(op.Port)
		}
	}
	return false
}
