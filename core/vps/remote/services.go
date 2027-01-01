package remote

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"warren/core/directory"
	"warren/core/lab"
	"warren/core/routing"
)

const pairRoot = "/etc/warren/pairs"
const jobs = "/etc/warren/service-jobs"

type Action struct {
	Route    string     `json:"route,omitempty"`
	Rules    []AWGRule  `json:"rules,omitempty"`
	Resource string     `json:"resource,omitempty"`
	Paths    *PathOrder `json:"paths,omitempty"`
	Sequence uint64     `json:"sequence"`
	Op       string     `json:"action"`
	Pair     string     `json:"pair,omitempty"`
	ID       string     `json:"id,omitempty"`
	Port     int        `json:"port,omitempty"`
	SNI      string     `json:"sni,omitempty"`
	Client   string     `json:"client,omitempty"`
	Profile  string     `json:"profile,omitempty"`
}
type task struct {
	Job     string     `json:"job"`
	Request Action     `json:"request"`
	Result  string     `json:"result"`
	Started int64      `json:"started"`
	Report  *HopReport `json:"report,omitempty"`
	Error   string     `json:"error,omitempty"`
	Binding string     `json:"binding,omitempty"`
}
type pairView struct {
	Name    string      `json:"name"`
	Plans   []HopReport `json:"plans"`
	Invalid bool        `json:"invalid,omitempty"`
}

func (a Action) valid() bool {
	if (a.Route != "" || a.Rules != nil) && (a.Pair != "" || a.Op != "awg-create" && a.Op != "awg-route") {
		return false
	}
	if a.Resource != "" && (a.Pair != "" || a.Op != "awg-create") {
		return false
	}
	if a.Sequence == 0 || a.Paths != nil && (a.Op != "prepare" || a.Pair == "" || !a.Paths.valid()) {
		return false
	}
	if a.Pair == "" {
		return a.ID == "" && a.Port == 0 && a.SNI == "" && a.validModule()
	}
	if !nodeIDPattern.MatchString(a.Pair) || a.Client != "" || a.Profile != "" {
		return false
	}
	if a.Op == "prepare" {
		return a.Port >= 1024 && a.Port <= 65531 && a.ID == "" && a.SNI == ""
	}
	if !idPattern.MatchString(a.ID) {
		return false
	}
	if a.Op == "rotate" {
		return a.Port >= 1024 && a.Port <= 65531 && (a.SNI == "" || validOrigin(a.SNI))
	}
	switch a.Op {
	case "health", "verify", "publish", "check", "activate", "rollback", "pause", "resume", "recover", "remove", "revoke", "finalize", "forget":
		return a.Port == 0 && a.SNI == ""
	}
	return false
}
func (a Action) home() string { return filepath.Join(pairRoot, a.Pair) }
func (a Action) binding() (string, error) {
	if !a.valid() {
		return "", errTarget
	}
	rec, e := lab.HopRecord()
	if e == nil && rec.Sequence != a.Sequence {
		return "", lab.ErrPanelState
	}
	if e != nil || rec.Active != rec.Desired && a.Op != "rollback" && a.Op != "activate" && a.Op != "health" || rec.Pending != nil {
		return "", errStale
	}
	if a.Pair == "" {
		return moduleBinding(a)
	}
	home := a.home()
	if !private(pairRoot, true) || !private(home, true) {
		return "", errStore
	}
	parts := []string{rec.Active}
	for _, slot := range []string{"entry", "exit"} {
		t := transport{home: filepath.Join(home, slot)}
		if !private(t.home, true) || t.load() != nil || !t.dst.Managed {
			return "", errTarget
		}
		parts = append(parts, t.binding)
	}
	if a.ID != "" {
		b, e := read(filepath.Join(home, "hop-"+a.ID+".json"), 64<<10)
		if e != nil {
			return "", e
		}
		parts = append(parts, digest(b))
		report, e := RunHop(home, "status", a.ID, 0, false, false, nil)
		if e != nil {
			return "", e
		}
		if a.Op == "rotate" && (!report.Current || report.State != "active" || !report.Persistent || (a.Port < report.Port+5 && a.Port+5 > report.Port)) {
			return "", errStale
		}
		if a.Op == "forget" && report.State != "removed" {
			return "", errStale
		}
		if a.Op == "remove" && report.State != "removed" && report.State != "restored" && report.State != "prepared" && report.State != "verified" && report.State != "published" && report.State != "removing" && report.State != "sender" && report.State != "receiver" {
			return "", errStale
		}
	}
	return digest([]byte(strings.Join(parts, "/"))), nil
}
func allPairs() []pairView {
	var out []pairView
	if !private(pairRoot, true) {
		return out
	}
	dirs, _ := os.ReadDir(pairRoot)
	for _, d := range dirs {
		if !d.IsDir() || !nodeIDPattern.MatchString(d.Name()) {
			continue
		}
		home := filepath.Join(pairRoot, d.Name())
		if !private(home, true) {
			continue
		}
		row := pairView{Name: d.Name(), Plans: []HopReport{}}
		files, e := os.ReadDir(home)
		row.Invalid = e != nil
		for _, file := range files {
			id := strings.TrimSuffix(strings.TrimPrefix(file.Name(), "hop-"), ".json")
			if !idPattern.MatchString(id) || "hop-"+id+".json" != file.Name() {
				continue
			}
			report, e := RunHop(home, "status", id, 0, false, false, nil)
			if e != nil {
				row.Invalid = true
				continue
			}
			row.Plans = append(row.Plans, report)
		}
		out = append(out, row)
	}
	return out
}
func lockJobs() (*os.File, error) {
	if err := os.Mkdir(jobs, 0700); err != nil && !os.IsExist(err) {
		return nil, errStore
	}
	if !private(jobs, true) {
		return nil, errStore
	}
	f, e := os.Open(jobs)
	if e != nil {
		return nil, errStore
	}
	if syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB) != nil {
		f.Close()
		return nil, errStale
	}
	return f, nil
}
func (t *task) save() error {
	data, e := json.Marshal(t)
	if e != nil {
		return errStore
	}
	return (&manager{home: jobs}).store("current.json", data)
}
func currentTask() *task {
	if !private(jobs, true) {
		return nil
	}
	b, e := read(filepath.Join(jobs, "current.json"), 16384)
	var t task
	if e != nil || routing.DecodeObject(b, &t) != nil || !idPattern.MatchString(t.Job) || !t.Request.valid() {
		return nil
	}
	return &t
}

// Local status never contacts a VPS. A released lock and unfinished journal
// mark an interrupted worker. Never replay a network request on read.
func Services() map[string]any {
	t := currentTask()
	if t != nil {
		t.Binding = ""
		if t.Result == "running" {
			if f, e := lockJobs(); e == nil {
				f.Close()
				t.Result = "interrupted"
			}
		}
	}
	return map[string]any{"directories": directory.Saved(devices), "backup": backupStatus(), "pairs": allPairs(), "task": t, "modules": moduleStatus()}
}
func Submit(session, payload, token string) (map[string]any, error) {
	var kind struct {
		Backup    string `json:"backup"`
		Directory string `json:"directory"`
	}
	if json.Unmarshal([]byte(payload), &kind) == nil && kind.Backup != "" {
		return backupRequest(session, payload, token)
	}
	if kind.Directory != "" {
		return enroll(session, payload, token)
	}
	var a Action
	if routing.DecodeObject([]byte(payload), &a) != nil || !a.valid() {
		return nil, errTarget
	}
	f, e := lockJobs()
	if e != nil {
		return nil, e
	}
	defer f.Close()
	binding, e := a.binding()
	if e != nil {
		return nil, e
	}
	last := ""
	if prev := currentTask(); prev != nil {
		last = prev.Job
	}
	data, _ := json.Marshal([]any{a, binding, last})
	nonce, e := lab.ReviewService(session, token, data)
	if e != nil {
		return nil, e
	}
	if token == "" {
		return map[string]any{"token": nonce, "action": a.Op}, nil
	}
	// Return the new private profile only to the confirmed requester.
	// No key or QR enters the job journal, status or subsequent reads.
	if a.Op == "awg-create" {
		return createAWG(a)
	}
	t := task{Job: randomID(), Request: a, Binding: binding, Started: time.Now().Unix(), Result: "running"}
	if e = t.save(); e != nil {
		return nil, e
	}
	cmd := exec.Command("/usr/libexec/warren-core", "service-worker", t.Job)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	cmd.ExtraFiles = []*os.File{f}
	if e = cmd.Start(); e != nil {
		t.Result = "failed"
		_ = t.save()
		return nil, errStore
	}
	_ = cmd.Process.Release()
	return map[string]any{"job": t.Job}, nil
}

func ServiceWorker(id string) error {
	f := os.NewFile(3, "job-lock")
	if f == nil {
		return errStore
	}
	defer f.Close()
	got, e := f.Stat()
	want, x := os.Lstat(jobs)
	if e != nil || x != nil || !os.SameFile(got, want) || syscall.Flock(3, syscall.LOCK_EX|syscall.LOCK_NB) != nil {
		return errStore
	}
	syscall.CloseOnExec(3)
	t := currentTask()
	if t == nil || t.Job != id || t.Result != "running" {
		return errStale
	}
	a := t.Request
	key, e := a.binding()
	if e == nil && key != t.Binding {
		e = errStale
	}
	if e == nil {
		if a.Pair == "" {
			e = applyModule(a)
		} else {
			var paths *PathOrder
			if a.Op == "prepare" && a.Paths != nil {
				paths = a.Paths
			} else if a.Op == "prepare" {
				paths = &PathOrder{Order: []string{"reverse"}}
			}
			if err := protectChange(a.Op); err != nil {
				t.Result = "failed"
				t.Binding = ""
				t.Error = "Изменение отменено. Создайте полную копию или отключите защиту изменений VPS."
				return t.save()
			}
			r, err := RunMaintenance(a.home(), a.Op, a.ID, a.Port, true, false, paths, a.SNI)
			e = err
			if e == nil {
				t.Report = &r
			}
		}
	}
	t.Result = "done"
	t.Binding = ""
	if e != nil {
		t.Result = "failed"
		t.Error = "Действие не подтверждено. Сверьте состояние перед повтором."
		if e == errStale {
			t.Error = "План устарел или операция недоступна на этом этапе."
		}
		if e == errService {
			t.Error = "Проверьте состояние каждого VPS и повторите незавершённый шаг."
		}
		if a.Op == "awg-queues-on" || a.Op == "awg-queues-off" || a.Op == "qos" && hasAWG() {
			t.Error = "Проверьте профиль клиента, пакеты tc-full, kmod-ifb и kmod-sched-core и наличие чужих очередей на awg0. Обновите состояние перед повтором."
		}
	}
	return t.save()
}
