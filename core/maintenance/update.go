package maintenance

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"time"

	"syscall"
)

const home = "/etc/warren-maint"
const upload = "/tmp/warren-maint/candidate"
const trialSeconds = 300

var conflict = errors.New("состояние изменилось, повторите проверку")

type saved struct {
	Data    []byte
	Mode    os.FileMode
	NewHash string
}
type state struct {
	Guard   bool
	Current string
	Number  int64
	Trial   string
	Target  int64
	Hash    string
	Until   int64
	Boot    string
	Line    int
	Backup  map[string]saved
}
type Result struct {
	Release              *ReleaseJob `json:",omitempty"`
	Guard, CanProtect    bool
	OK                   bool
	Error                string `json:",omitempty"`
	Current, Trial, Hash string
	Seconds, Number      int64
	Line, Count          int
	Ready                bool
}
type Device struct {
	root      string
	boot      string
	now       int64
	reload    func(int) error
	reloadACL func() error
	healthy   func(int) bool
}

func (d Device) path(s string) string { return filepath.Join(d.root, s) }
func (d Device) read(p string, n int64) ([]byte, error) {
	f := d.path(p)
	st, e := os.Lstat(f)
	if e != nil {
		return nil, e
	}
	if !st.Mode().IsRegular() || st.Size() > n {
		return nil, bad
	}
	return os.ReadFile(f)
}
func atomic(p string, data []byte, mode os.FileMode) error {
	dir := filepath.Dir(p)
	f, e := os.CreateTemp(dir, ".wmaint-")
	if e != nil {
		return e
	}
	defer os.Remove(f.Name())
	if _, e = f.Write(data); e == nil {
		e = f.Chmod(mode)
	}
	if e == nil {
		e = f.Sync()
	}
	if closeErr := f.Close(); e == nil {
		e = closeErr
	}
	if e == nil {
		e = os.Rename(f.Name(), p)
	}
	if e != nil {
		return e
	}
	fd, e := os.Open(dir)
	if e != nil {
		return e
	}
	defer fd.Close()
	return fd.Sync()
}
func (d Device) save(s state) error {
	data, e := json.Marshal(s)
	if e != nil {
		return e
	}
	return atomic(d.path(home+"/state"), data, 0600)
}
func (d Device) load() (state, error) {
	var s state
	b, e := d.read(home+"/state", 64<<20)
	if os.IsNotExist(e) {
		return s, nil
	}
	if e != nil || json.Unmarshal(b, &s) != nil {
		return s, bad
	}
	return s, nil
}
func (d Device) target(p string) (os.FileMode, error) {
	f := d.path(p)
	dir := filepath.Dir(f)
	real, e := filepath.EvalSymlinks(dir)
	if e != nil || real != dir {
		return 0, bad
	}
	st, e := os.Lstat(f)
	if os.IsNotExist(e) && (p == aclPath || library.MatchString(p) || p == "/usr/lib/warren/VERSION" || p == "/usr/lib/warren/SUMS.txt") {
		return 0, nil
	}
	if e != nil || !st.Mode().IsRegular() || st.Mode().Perm() == 0 {
		return 0, bad
	}
	return st.Mode().Perm(), nil
}
func (d Device) line() int {
	_, a := os.Lstat(d.path(legacyPath))
	_, b := os.Lstat(d.path(corePath))
	if a == nil && os.IsNotExist(b) {
		return 1
	}
	if b == nil && os.IsNotExist(a) {
		return 2
	}
	return 0
}

// rpcd starts before the boot recovery service. Re-read ACLs even when
// application startup is deferred to procd's normal boot sequence.
func (d Device) refresh(s state, boot bool) error {
	if _, changed := s.Backup[aclPath]; changed {
		if d.reloadACL == nil {
			return bad
		}
		if e := d.reloadACL(); e != nil {
			return e
		}
	}
	if boot {
		return nil
	}
	return d.reload(s.Line)
}
func (d Device) rollback(s state, boot bool) error {
	if s.Trial == "" || len(s.Backup) == 0 {
		return conflict
	}
	if s.Guard {
		return d.recoverPodkop(s, boot)
	}
	for p, v := range s.Backup {
		if !validPath(s.Line, p) {
			return bad
		}
		if _, e := d.target(p); e != nil {
			return e
		}
		if v.Mode == 0 {
			if e := os.Remove(d.path(p)); e != nil && !os.IsNotExist(e) {
				return e
			}
		} else if e := atomic(d.path(p), v.Data, v.Mode); e != nil {
			return e
		}
	}
	if e := d.refresh(s, boot); e != nil {
		return e
	}
	return d.save(state{Current: s.Current, Number: s.Number})
}
func (d Device) matches(s state) bool {
	for p, x := range s.Backup {
		b, e := d.read(p, MaxSize)
		if e != nil || digest(b) != x.NewHash {
			return false
		}
	}
	return len(s.Backup) > 0
}
func (d Device) apply(s state, b Bundle) error {
	s.Backup = map[string]saved{}
	var size int64
	for p, data := range b.Files {
		mode, e := d.target(p)
		if e != nil {
			return e
		}
		var old []byte
		if mode != 0 {
			old, e = d.read(p, MaxSize)
			if e != nil {
				return e
			}
			if string(old) == string(data) {
				continue
			}
		}
		size += int64(len(old) + len(data))
		if size > 2*MaxSize {
			return bad
		}
		s.Backup[p] = saved{old, mode, digest(data)}
	}
	if len(s.Backup) == 0 {
		return errors.New("эта сборка уже установлена")
	}
	var fs syscall.Statfs_t
	if syscall.Statfs(d.path(home), &fs) != nil || int64(fs.Bavail)*int64(fs.Bsize) < 3*size+4<<20 {
		return errors.New("недостаточно места для безопасного отката")
	}
	s.Until = d.now + trialSeconds
	s.Boot = d.boot
	if e := d.save(s); e != nil {
		return e
	}
	for p, v := range s.Backup {
		mode := v.Mode
		if mode == 0 {
			mode = 0644
		}
		if e := atomic(d.path(p), b.Files[p], mode); e != nil {
			return e
		}
	}
	return d.refresh(s, false)
}
func (d Device) do(op, hash string) (Result, error) {
	var out Result
	lock, e := os.OpenFile(d.path(home+"/lock"), os.O_CREATE|os.O_RDWR, 0600)
	if e != nil {
		return out, e
	}
	defer lock.Close()
	for tries := 0; syscall.Flock(int(lock.Fd()), syscall.LOCK_EX|syscall.LOCK_NB) != nil; tries++ {
		if tries >= 25 || op == "tick" {
			return out, conflict
		}
		time.Sleep(40 * time.Millisecond)
	}
	s, e := d.load()
	if e != nil {
		return out, e
	}
	if s.Trial != "" && (s.Boot != d.boot || s.Until <= d.now || op == "boot") {
		if e = d.rollback(s, op == "boot"); e != nil {
			return out, e
		}
		s, e = d.load()
		if e != nil {
			return out, e
		}
	}
	if op == "tick" || op == "boot" {
		return out, nil
	}
	line := d.line()
	if line == 0 {
		return out, errors.New("нужна одна установленная версия Warren")
	}
	out = Result{Current: s.Current, Number: s.Number, Line: line, Trial: s.Trial, Hash: s.Hash, Count: len(s.Backup)}
	if s.Trial != "" {
		out.Seconds = s.Until - d.now
	}
	switch op {
	case "stable", "beta", "upgrade", "upgrade-file":
		return d.queue(op, hash, s)
	case "status":
		if line == 2 {
			j := d.job()
			if j.Phase == "installed" && s.Trial == "" && j.Build != "" {
				if j.Build == s.Current {
					j.Phase = "confirmed"
					j.Message = "Установка подтверждена."
				} else {
					j.Phase = "returned"
					j.Message = "Пробная версия не активна. Проверьте текущую сборку."
				}
			}
			out.Release = &j
		}
		out.Ready = d.healthy(line)
		out.Guard = s.Guard
		out.CanProtect = line == 1 && d.canProtect()
	case "protect":
		if line != 1 || s.Trial != "" {
			return out, conflict
		}
		return d.protect(s)
	case "inspect", "apply", "install-release":
		if s.Trial != "" {
			return out, conflict
		}
		src := upload
		if op == "install-release" {
			src = onlinePackage
		} else if d.job().busy() {
			return out, conflict
		}
		data, e := d.read(src, MaxSize)
		if e != nil {
			return out, bad
		}
		pub, e := d.read(home+"/public", 32)
		if e != nil {
			return out, bad
		}
		b, e := verify(data, pub)
		if e != nil || b.Line != line || b.Number <= s.Number {
			return out, bad
		}
		if !d.compatible(b) {
			return out, incompatible
		}
		out.Hash = digest(data)
		out.Trial = b.Build
		out.Count = len(b.Files)
		out.Number = b.Number
		if op == "inspect" {
			return out, nil
		}
		if hash != out.Hash || !d.healthy(line) {
			return out, conflict
		}
		s.Trial = b.Build
		s.Target = b.Number
		s.Hash = hash
		s.Line = line
		if e = d.apply(s, b); e != nil {
			pending, err := d.load()
			if err == nil && pending.Trial != "" {
				if err = d.rollback(pending, false); err != nil {
					return out, errors.New("требуется повтор отката по SSH")
				}
			}
			return out, e
		}
		os.Remove(d.path(src))
		out.Seconds = trialSeconds
	case "confirm", "rollback":
		if s.Trial == "" || s.Hash != hash || s.Line != line {
			return out, conflict
		}
		if op == "rollback" {
			return out, d.rollback(s, false)
		}
		if s.Guard {
			if !d.canProtect() || !d.healthy(line) {
				return out, conflict
			}
			if data, e := d.read(podkop, 2<<20); e != nil || len(data) == 0 {
				return out, bad
			}
			return out, d.save(state{Current: s.Current, Number: s.Number})
		}
		if !d.matches(s) || !d.healthy(line) {
			return out, conflict
		}
		return out, d.save(state{Current: s.Trial, Number: s.Target})
	default:
		return out, bad
	}
	return out, nil
}
func (d Device) Run(op, hash string) Result {
	out, e := d.do(op, hash)
	if e == nil {
		out.OK = true
		return out
	}
	msg := "не удалось применить обновление, проверьте состояние и свободное место"
	var pe *os.PathError
	if !errors.As(e, &pe) {
		msg = e.Error()
	}
	return Result{Error: msg}
}
