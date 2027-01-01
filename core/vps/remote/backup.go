package remote

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"warren/core/lab"
	"warren/core/recovery"
	"warren/core/routing"
	"warren/core/vivpn"
)

var errRestoreProfile = errors.New("не удалось создать профиль. Проверьте версию Mihomo, свободное место и отсутствие другого активного движка")
var errAWGConflict = errors.New("AWG занят или несовместим. Проверьте версию ядра, подсеть, порт и правила firewall")

const backupHome = "/etc/warren/recovery"

type BackupRequest struct {
	Policy  *BackupPolicy   `json:"policy,omitempty"`
	Hash    string          `json:"hash,omitempty"`
	Invited bool            `json:"invited,omitempty"`
	Op      string          `json:"backup"`
	Share   *recovery.Share `json:"share,omitempty"`
	Name    string          `json:"name,omitempty"`
	Pair    string          `json:"pair,omitempty"`
	Client  string          `json:"client,omitempty"`
	Host    string          `json:"host,omitempty"`
	Source  string          `json:"source,omitempty"`
	Port    int             `json:"port,omitempty"`
	ID      string          `json:"id,omitempty"`
	IP      string          `json:"ip,omitempty"`
	Public  string          `json:"public,omitempty"`
	Pin     string          `json:"pin,omitempty"`
	Fenced  bool            `json:"fenced,omitempty"`
}
type backupResult struct {
	Hash    string   `json:"hash,omitempty"`
	ID      string   `json:"id"`
	Op      string   `json:"op"`
	State   string   `json:"state"`
	Message string   `json:"message,omitempty"`
	Files   []string `json:"files,omitempty"`
	Started int64    `json:"started"`
}

func initializeBackup() error {
	if !private("/etc/warren", true) {
		return errStore
	}
	if e := os.Mkdir(backupHome, 0700); e != nil && !os.IsExist(e) || !private(backupHome, true) {
		return errStore
	}
	return nil
}
func saveBackupFile(name string, x any) error {
	b, e := json.Marshal(x)
	if e != nil {
		return errStore
	}
	return (&manager{home: backupHome}).store(name, b)
}
func loadBackupFile(name string, x any) bool {
	b, e := read(filepath.Join(backupHome, name), 65536)
	return e == nil && json.Unmarshal(b, x) == nil
}
func backupStatus() obj {
	var last Snapshot
	var cfg recovery.Share
	var job backupResult
	ready := private(backupHome, true) && loadBackupFile("share.json", &cfg) && cfg.Valid()
	loadBackupFile("last.json", &last)
	if loadBackupFile("job.json", &job) && job.State == "running" {
		if f, e := lockJobs(); e == nil {
			f.Close()
			job.State = "interrupted"
		}
	}
	last.Stamp = ""
	last.Rights = nil
	var u usage
	var full Snapshot
	loadBackupFile("usage.json", &u)
	if ready && cfg.Local {
		if _, actual, e := inventory(recovery.LocalDir); e == nil {
			u.Count, u.Bytes = actual.Count, actual.Bytes
		}
	}
	loadBackupFile("full.json", &full)
	if last.Name != "" && last.Expected == last.Verified {
		full = last
	}
	return obj{
		"policy": policy(cfg.Local), "usage": u, "success": full.Created,
		"stale":    ready && (full.Created == 0 || time.Now().Unix()-full.Created > 48*3600),
		"transfer": ensureTransfer(), "awg_pending": private(awgPending, false),
		"ready": ready, "local": ready && cfg.Local, "last": last, "job": job,
		"clients": clients(), "cifs": hasCIFS(),
	}
}
func hasCIFS() bool {
	b, _ := os.ReadFile("/proc/filesystems")
	return strings.Contains(string(b), "\tcifs\n")
}
func (c BackupRequest) valid() bool {
	if (c.Policy != nil && c.Op != "policy") || (c.Hash != "" && c.Op != "import") {
		return false
	}
	if c.Invited && c.Op != "client" {
		return false
	}
	if c.Share != nil && (!c.Share.Valid() || c.Op != "configure" && c.Op != "import" && c.Op != "list" && c.Op != "restore" && c.Op != "verify") {
		return false
	}
	switch c.Op {
	case "policy":
		return c.Policy != nil && c.Policy.valid()
	case "import":
		return c.Share != nil && c.Share.Local && validBundleHash(c.Hash)
	case "export":
		return recovery.ValidName(c.Name, "router")
	case "configure":
		return c.Share != nil
	case "list", "save", "install-cifs":
		return true
	case "restore", "verify":
		return recovery.ValidName(c.Name, "router")
	case "replace", "preflight":
		return recovery.ValidName(c.Name, "router") && eligibleNode(c.Pair) && c.Fenced && c.Public != "" && c.Pin != ""
	case "client":
		return eligibleNode(c.Pair) && c.ID == "" && nodeIDPattern.MatchString(c.Client) && c.Port >= 1024 && c.Port <= 65533
	case "invite", "publish-client", "retry", "revoke", "link", "check-client":
		return eligibleNode(c.Pair) && idPattern.MatchString(c.ID)
	}
	return false
}
func backupRequest(session, payload, token string) (obj, error) {
	var c BackupRequest
	if routing.DecodeObject([]byte(payload), &c) != nil || !c.valid() {
		return nil, errTarget
	}
	if initializeBackup() != nil {
		return nil, errStore
	}
	f, e := lockJobs()
	if e != nil {
		return nil, e
	}
	defer f.Close()
	var j backupResult
	loadBackupFile("job.json", &j)
	binding := []byte("backup-v1\n" + j.ID + "\n" + payload)
	if c.Pair != "" {
		if !private(pairRoot, true) || !private(filepath.Join(pairRoot, c.Pair), true) {
			return nil, errTarget
		}
		h, e := controllers(filepath.Join(pairRoot, c.Pair))
		if e != nil {
			return nil, e
		}
		binding = append(binding, []byte(h.m.binding+h.e.binding)...)
	}
	if c.Op == "invite" || c.Op == "publish-client" || c.Op == "link" || c.Op == "check-client" || c.Op == "retry" || c.Op == "revoke" {
		h, e := getClient(c)
		if e != nil {
			return nil, e
		}
		binding = append(binding, []byte(h.p.Assignment+h.p.Phase)...)
	}
	nonce, e := lab.ReviewService(session, token, binding)
	if e != nil {
		return nil, e
	}
	if token == "" {
		return obj{"token": nonce}, nil
	}
	if c.Op == "link" || c.Op == "invite" || c.Op == "publish-client" {
		var last Snapshot
		if !loadBackupFile("last.json", &last) || last.Stamp == "" || last.Verified == 0 {
			return nil, errStale
		}
		stamp, err := backupStamp()
		if err != nil || last.Stamp != stamp || last.Verified != last.Expected {
			return nil, errStale
		}
		h, e := getClient(c)
		if e != nil || h.p.clientLink() == "" {
			return nil, errTarget
		}
		if c.Op != "link" {
			action := "issue"
			if c.Op == "publish-client" {
				action = "update"
			}
			code, err := manageGrant(h, action)
			if err != nil {
				return nil, err
			}
			return obj{"invitation": code, "published": true}, nil
		}
		if h.p.Invited {
			return nil, errTarget
		}
		return obj{"link": h.p.clientLink()}, nil
	}
	j = backupResult{ID: randomID(), Started: time.Now().Unix(), Op: c.Op, State: "running"}
	if e = saveBackupFile("job.json", j); e != nil {
		return nil, e
	}
	// The share credentials travel on a private pipe, not argv or the job log.
	cmd := exec.Command("/usr/libexec/warren-core", "backup-worker", j.ID)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	cmd.ExtraFiles = []*os.File{f}
	r, w, e := os.Pipe()
	if e != nil {
		return nil, e
	}
	defer r.Close()
	cmd.Stdin = r
	if e = cmd.Start(); e != nil {
		w.Close()
		return nil, e
	}
	_, e = io.Copy(w, strings.NewReader(payload))
	w.Close()
	_ = cmd.Process.Release()
	if e != nil {
		return nil, e
	}
	return obj{"job": j.ID}, nil
}
func BackupWorker(id string) error {
	f := os.NewFile(3, "backup-lock")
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
	var j backupResult
	var c BackupRequest
	b, e := io.ReadAll(io.LimitReader(os.Stdin, 24577))
	if e != nil || len(b) > 24576 || routing.DecodeObject(b, &c) != nil || !c.valid() || !loadBackupFile("job.json", &j) || j.State != "running" || j.ID != id || c.Op != j.Op {
		return errStore
	}
	return j.execute(c)
}
func (j *backupResult) execute(c BackupRequest) error {
	j.finish(j.work(c))
	return saveBackupFile("job.json", j)
}
func (j *backupResult) finish(e error) {
	if e == nil && j.State != "partial" {
		j.State = "done"
	}
	if e != nil {
		j.State = "failed"
		j.Message = "Операция не завершена. Проверьте привязку, доступ и состояние узлов."
		for _, known := range []error{errRestoreProfile, errAWGConflict, errBundle, errCopy, errInUse, errPair, errHistory, errDNSPending, errRevoked, recovery.ErrArchive, recovery.ErrShare, errStale, errTarget, errArtifact, errSSH, errHopSSH, errHost, errRole, lab.ErrHopProbe, lab.ErrHopDomain, errService, errConflict} {
			if errors.Is(e, known) {
				j.Message = known.Error()
				break
			}
		}
	}
}

func (j *backupResult) work(c BackupRequest) error {
	if e := resumeMove(); e != nil {
		return e
	}
	if c.Op == "check-client" {
		if e := checkClient(c); e != nil {
			return e
		}
		j.Message = "Адрес клиента и действующий допуск на выходе подтверждены. Проверьте подключение с клиентского роутера."
		return nil
	}
	if c.Op == "install-cifs" {
		if !hasCIFS() {
			if _, e := localCommand(90, nil, "/usr/bin/apk", "update"); e != nil {
				return errService
			}
			if _, e := localCommand(180, nil, "/usr/bin/apk", "add", "kmod-fs-cifs"); e != nil {
				return errService
			}
			if !hasCIFS() {
				_, _ = localCommand(10, nil, "/sbin/modprobe", "cifs")
			}
		}
		if !hasCIFS() {
			return errService
		}
		return nil
	}
	if c.Op == "import" {
		name, err := importBundle(c.Share.Key, c.Hash)
		if err != nil {
			return err
		}
		j.Files = []string{name}
		j.Message = "Комплект проверен. Для применения подтвердите восстановление отдельно."
		return nil
	}
	if c.Op == "revoke" {
		if e := revokeClient(c); e != nil {
			return e
		}
	}
	var cfg recovery.Share
	if c.Share != nil {
		cfg = *c.Share
	} else if !loadBackupFile("share.json", &cfg) {
		return recovery.ErrShare
	}
	if !cfg.Valid() {
		return recovery.ErrShare
	}
	if c.Op == "policy" {
		j.Message = "Расписание сохранено."
		if c.Policy.Prune {
			j.Message += " Очистка выполняется после следующей полной копии."
		}
		return savePolicy(cfg.Local, *c.Policy)
	}
	err := cfg.With(func(v recovery.Vault) error {
		switch c.Op {
		case "export":
			var e error
			j.Hash, e = exportBundle(v, c.Name)
			return e
		case "configure":
			_, previous := os.Lstat(filepath.Join(backupHome, "share.json"))
			existing, e := v.List("router")
			if e != nil {
				return e
			}
			// Prove read/write access before accepting a new target.
			if e := testShare(v); e != nil {
				return e
			}
			if e := saveBackupFile("share.json", cfg); e != nil {
				return e
			}
			if e := saveBackupFile("last.json", Snapshot{}); e != nil {
				return e
			}
			resetSummary()
			if cfg.Local && os.IsNotExist(previous) && len(existing) == 0 && !hasPolicy(true) {
				p := defaults(true)
				p.Prune = true
				if e := savePolicy(true, p); e != nil {
					return e
				}
			}
			if _, err := os.Stat(lab.PersistentRoot); os.IsNotExist(err) {
				return nil
			}
		case "list":
			files, e := v.List("router")
			if e != nil {
				return e
			}
			j.Files = files[:min(64, len(files))]
			return nil
		case "verify", "restore":
			if e := restoreBackup(v, c.Name, c.Op == "restore"); e != nil {
				return e
			}
			if c.Op == "restore" {
				resetSummary()
				if e := saveBackupFile("last.json", Snapshot{}); e != nil {
					return e
				}
				j.Message = "Профиль восстановлен. Проверьте модули и запустите маршрутизацию в мастере."
				return saveBackupFile("share.json", cfg)
			}
			j.Message = "Архив прочитан, реквизиты и профиль проверены."
			return nil
		case "preflight", "replace":
			if e := replaceVPS(v, c, c.Op == "replace"); e != nil {
				return e
			}
			if c.Op == "preflight" {
				j.Message = "Проверены адрес, SSH, профиль и зависимые выходы. Серверы не изменены."
				return nil
			}
			j.Message = "Перенос завершён. Обновите DNS или числовой IP и нажмите «Проверить адрес и права» у каждого клиента. Повторный перенос не требуется."
		case "client", "retry":
			if e := testShare(v); e != nil {
				return e
			}
			if _, e := pinned(filepath.Join(pairRoot, c.Pair, "exit"), "warren-recovery.py", recoveryHelper, 65536); e != nil {
				return errArtifact
			}
			if c.Op == "client" && policy(cfg.Local).BeforeVPS {
				if e := snapshotBeforeVPS(v); e != nil {
					return e
				}
			}
			if e := provisionClient(c); e != nil {
				return e
			}
		}
		if e := writeBackup(v, j.Op); e != nil {
			if c.Op == "replace" || c.Op == "revoke" || c.Op == "client" || c.Op == "retry" {
				j.State = "partial"
				j.Message = "Изменение применено, но новая копия не подтверждена. Проверьте хранилище и создайте копию без повтора операции."
				return nil
			}
			return e
		}
		var saved Snapshot
		if loadBackupFile("last.json", &saved) && saved.Expected > saved.Verified {
			j.State = "partial"
			j.Message += " Сохранено состояние роутера. Часть VPS не подтвердила настройки. Повторите создание копии."
		}
		return nil
	})
	if err != nil && c.Op == "revoke" {
		j.State = "partial"
		j.Message = "Отзыв выполнен на обоих VPS. Создайте новую копию для записи отзыва."
		return nil
	}
	return err
}

func testShare(v recovery.Vault) error {
	files, e := v.List("router")
	if e != nil {
		return e
	}
	if len(files) > 0 {
		if _, e = v.Read("router", files[0]); e != nil {
			return e
		}
	}
	if _, e = revokedIDs(v); e != nil {
		return e
	}
	name, e := v.Save("rights", []byte("[]"))
	if e != nil {
		return e
	}
	_, e = v.Read("rights", name)
	return e
}
func backupStamp() (string, error) {
	raw, e := lab.ExportProfile()
	if e != nil {
		return "", e
	}
	m, e := collectModules("/etc/warren")
	if e != nil {
		return "", e
	}
	b, _ := json.Marshal(m)
	sig := []string{digest(raw), digest(b)}
	pairs, e := os.ReadDir(pairRoot)
	if e != nil && !os.IsNotExist(e) {
		return "", e
	}
	for _, p := range pairs {
		if !p.IsDir() || !eligibleNode(p.Name()) {
			continue
		}
		home := filepath.Join(pairRoot, p.Name())
		h, e := controllers(home)
		if e != nil {
			return "", e
		}
		sig = append(sig, p.Name(), h.m.binding, h.e.binding)
		files, e := os.ReadDir(home)
		if e != nil {
			return "", e
		}
		for _, f := range files {
			if memberFile.MatchString(f.Name()) {
				raw, e := read(filepath.Join(home, f.Name()), 65536)
				if e != nil {
					return "", e
				}
				sig = append(sig, digest(raw))
			}
		}
	}
	return digest([]byte(strings.Join(sig, ":"))), nil
}
func writeBackup(v recovery.Vault, reason string) error {
	var last Snapshot
	loadBackupFile("last.json", &last)
	if e := requireHistory(v, last.Rights); e != nil {
		return e
	}
	if e := recordRevocations(v); e != nil {
		return e
	}
	before, e := backupStamp()
	if e != nil {
		return e
	}
	profile, e := lab.ExportProfile()
	if e != nil {
		return e
	}
	modules, e := collectModules("/etc/warren")
	if e != nil {
		return e
	}
	net, rep, e := captureNetwork(v, last, true)
	if e != nil {
		return e
	}
	after, e := backupStamp()
	if e != nil || before != after {
		return errStale
	}
	// Keep retrying an offline VPS without filling flash with identical
	// partial archives. Explicit user snapshots remain independent versions.
	if reason == "auto" && last.Expected > last.Verified && last.Stamp == after && rep.Verified <= last.Verified && rep.Expected > rep.Verified {
		if _, e := v.Read("router", last.Name); e == nil {
			return errCopy
		}
	}
	rep.Stamp = after
	rep, e = commitSnapshot(v, RouterImage{Version: 1, Profile: profile, Modules: modules, Reason: reason, Partial: rep.Verified != rep.Expected}, net, rep)
	if e != nil {
		return e
	}
	if e = saveBackupFile("last.json", rep); e != nil {
		return e
	}
	if rep.Expected == rep.Verified {
		if e = saveBackupFile("full.json", rep); e != nil {
			return e
		}
	}
	updateUsage(v, policy(v.Dir == recovery.LocalDir), rep)
	return nil
}
func restoreBackup(v recovery.Vault, name string, apply bool) error {
	r, network, zip, e := readSnapshot(v, name)
	if e != nil {
		return e
	}
	if e = lab.VerifyProfile(r.Profile); e != nil {
		return errCopy
	}
	parent := "/etc/warren"
	tmp, e := os.MkdirTemp(parent, ".recover-")
	if e != nil {
		return e
	}
	defer os.RemoveAll(tmp)
	if e = stagePairs(tmp, network, zip); e != nil {
		return e
	}
	if b, ok := r.Modules["awg/server.json"]; ok {
		var awg awgServer
		if len(b) > 192<<10 || routing.DecodeObject(b, &awg) != nil || !awg.valid(lanPrefix()) {
			return errCopy
		}
	}
	if b, ok := r.Modules["vivpn/account.json"]; ok && !vivpn.ValidAccount(b) {
		return errCopy
	}
	if !apply {
		return nil
	}
	if e = attestClients(tmp, network, func(h *hopController) error { return checkExit(h, h, false) }); e != nil {
		return e
	}
	if _, e = lab.RestoreProfile(r.Profile, false); e != nil {
		return errInUse
	}
	for k, b := range r.Modules {
		path := filepath.Join(parent, k)
		if _, e = os.Lstat(path); !os.IsNotExist(e) {
			old, e := read(path, 1<<20)
			if e != nil || !bytes.Equal(old, b) {
				return errInUse
			}
		}
	}
	if len(r.Modules["awg/server.json"]) > 0 && !hasAWG() {
		if !canInstallAWG() {
			return errAWGConflict
		}
		if !installedAWGPackages() {
			if e = installAWGPackages(); e != nil {
				return e
			}
		}
	}
	if len(network.Pairs) > 0 {
		if _, e = os.Lstat(pairRoot); !os.IsNotExist(e) {
			dirs, e := os.ReadDir(pairRoot)
			if e != nil || !private(pairRoot, true) || len(dirs) != len(network.Pairs) {
				return errInUse
			}
			for n, pair := range network.Pairs {
				got, e := capturePair(filepath.Join(pairRoot, n), &Snapshot{}, false)
				a, _ := json.Marshal(got)
				b, _ := json.Marshal(pair)
				if e != nil || !bytes.Equal(a, b) {
					return errInUse
				}
			}
		} else if os.Rename(tmp, pairRoot) != nil {
			return errStore
		}
	}
	for k, b := range r.Modules {
		if e = safeWrite(parent, k, b); e != nil {
			return e
		}
	}
	if len(r.Modules["awg/server.json"]) > 0 {
		if _, e = loadAWG(); e != nil {
			return e
		}
		// Restoring a snapshot must not enable network access before the
		// operator starts the restored profile, even across a reboot.
		if e = saveBackupFile("awg-pending.json", digest(r.Modules["awg/server.json"])); e != nil {
			return e
		}
	}
	if len(r.Modules["vivpn/account.json"]) > 0 {
		if e = vivpn.Install(); e != nil || !vivpn.Configured() {
			return errCopy
		}
	}
	if _, e = lab.RestoreProfile(r.Profile, true); e != nil {
		return errRestoreProfile
	}
	return nil
}

// A single procd instance coalesces edits. Never write an unchanged profile
// more than once per day. No NAS or SSH requests until explicitly configured.
func BackupWatch() {
	var timer schedule
	for {
		resumeRestoredAWG()
		time.Sleep(time.Minute)
		timer.backupTick()
	}
}

const awgPending = backupHome + "/awg-pending.json"

// Started by procd after first activation. A crash or a busy job lock
// leaves the marker for the next tick. Never resume a different profile.
func resumeRestoredAWG() {
	if !private(awgPending, false) {
		return
	}
	lock, e := lockJobs()
	if e != nil {
		return
	}
	defer lock.Close()
	var want string
	if !loadBackupFile("awg-pending.json", &want) {
		return
	}
	rec, e := lab.HopRecord()
	if e != nil || rec.Active != rec.Desired {
		return
	}
	raw, e := read(awgFile, 192<<10)
	if e != nil || digest(raw) != want {
		return
	}
	s, e := loadAWG()
	if e != nil || startAWG(s) != nil {
		return
	}
	if _, e = localCommand(6, nil, awgInit, "enable"); e == nil {
		_ = os.Remove(awgPending)
	}
}
func (s *schedule) backupTick() {
	cleanupTransfer()
	if !private(backupHome, true) {
		return
	}
	var cfg recovery.Share
	var last Snapshot
	if !loadBackupFile("share.json", &cfg) || !cfg.Valid() {
		return
	}
	lock, e := lockJobs()
	if e != nil {
		return
	}
	defer lock.Close()
	if resumeMove() != nil {
		return
	}
	p := policy(cfg.Local)
	now := time.Now().UTC()
	if (!p.Daily && !p.Changes) || now.Before(s.retry) {
		return
	}
	loadBackupFile("last.json", &last)
	stamp := last.Stamp
	if p.Changes {
		stamp, e = backupStamp()
		if e != nil {
			return
		}
	}
	if !s.due(p, now, last, stamp) {
		return
	}
	j := backupResult{ID: randomID(), Started: time.Now().Unix(), Op: "auto", State: "running"}
	if saveBackupFile("job.json", j) != nil || j.execute(BackupRequest{Op: "auto"}) != nil || j.State != "done" {
		s.retry = time.Now().Add(15 * time.Minute)
	} else {
		*s = schedule{}
	}
}

// SaveLocal is synchronous for external SSH collectors. No SMB fallback,
// secret arguments or success response for a partially verified snapshot.
func SaveLocal() (string, error) {
	f, e := lockJobs()
	if e != nil {
		return "", e
	}
	defer f.Close()
	var cfg recovery.Share
	if !private(backupHome, true) || !loadBackupFile("share.json", &cfg) || !cfg.Valid() || !cfg.Local {
		return "", recovery.ErrShare
	}
	op := "save"
	if os.Getenv("WARREN_BACKUP_REASON") == "update" {
		op = "update"
	}
	j := backupResult{ID: randomID(), Started: time.Now().Unix(), Op: op, State: "running"}
	if saveBackupFile("job.json", j) != nil || j.execute(BackupRequest{Op: "save", Share: &cfg}) != nil || j.State != "done" {
		return "", errCopy
	}
	var last Snapshot
	if !loadBackupFile("last.json", &last) || !recovery.ValidName(last.Name, "router") || last.Expected != last.Verified {
		return "", errCopy
	}
	return last.Name, nil
}
