// Package state stores immutable routing generations and a durable transition
// journal. It does not start processes, change routing, or infer runtime health.
package state

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"syscall"
	"time"

	"warren/core/routing"
)

const maxBundleBytes = 64 << 20
const reserveBytes = 8 << 20

var ErrBusy = fault(3, "другая операция уже выполняется")
var idPattern = regexp.MustCompile(`^[0-9a-f]{32}$`)
var sumPattern = regexp.MustCompile(`^[0-9a-f]{64}$`)
var buildPattern = regexp.MustCompile(`^[a-zA-Z0-9._-]{1,64}$`)
var providerPattern = regexp.MustCompile(`^lists/lst-[a-z][a-z0-9_-]{0,47}\.txt$`)

func fault(code int, message string) error { return &routing.Error{Code: code, Message: message} }
func nonce() (string, error) {
	b := make([]byte, 16)
	if _, e := rand.Read(b); e != nil {
		return "", e
	}
	return hex.EncodeToString(b), nil
}
func digest(b []byte) string { s := sha256.Sum256(b); return hex.EncodeToString(s[:]) }
func encode(v any) []byte    { b, _ := json.MarshalIndent(v, "", "  "); return append(b, '\n') }
func stamp() string          { return time.Now().UTC().Format(time.RFC3339Nano) }

type Journal struct {
	ID     string `json:"id"`
	Kind   string `json:"kind"`
	Target string `json:"target,omitempty"`
	Base   string `json:"base,omitempty"`
	Phase  string `json:"phase"`
}
type Outcome struct {
	ID     string `json:"id"`
	Result string `json:"result"`
}
type Record struct {
	Version      int      `json:"version"`
	Installation string   `json:"installation"`
	Revision     uint64   `json:"desired_revision"`
	Sequence     uint64   `json:"sequence"`
	Desired      string   `json:"desired,omitempty"`
	Active       string   `json:"active,omitempty"`
	Previous     string   `json:"previous,omitempty"`
	Enabled      bool     `json:"enabled"`
	Protection   string   `json:"protection"`
	Pending      *Journal `json:"pending,omitempty"`
	Last         *Outcome `json:"last_operation,omitempty"`
}
type Manifest struct {
	Version            int               `json:"version"`
	Installation       string            `json:"installation"`
	ID                 string            `json:"id"`
	Revision           uint64            `json:"desired_revision"`
	CredentialRevision string            `json:"credential_revision"`
	CreatedAt          string            `json:"created_at"`
	EngineSHA256       string            `json:"engine_sha256"`
	EngineBuild        string            `json:"engine_build"`
	Files              map[string]string `json:"files"`
}

// Generation is metadata only. Private artifact digests never leave the store API.
type Generation struct {
	ID                 string `json:"id"`
	Revision           uint64 `json:"desired_revision"`
	CredentialRevision string `json:"credential_revision"`
	EngineSHA256       string `json:"engine_sha256"`
	EngineBuild        string `json:"engine_build"`
}
type Snapshot struct {
	Record          Record `json:"state"`
	Mode            string `json:"mode"`
	ReadyToApply    bool   `json:"ready_to_apply"`
	RuntimeVerified bool   `json:"runtime_verified"`
}
type Store struct {
	root       string
	afterWrite func() error
	writeStep  func(string, Record) error // package-private fault observation; never exposed by CLI/env
}

func syncDir(path string) error {
	f, e := os.Open(path)
	if e != nil {
		return e
	}
	defer f.Close()
	return f.Sync()
}
func writeFile(path string, b []byte, mode os.FileMode) error {
	f, e := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, mode)
	if e != nil {
		return e
	}
	_, e = f.Write(b)
	if e == nil {
		e = f.Sync()
	}
	ce := f.Close()
	if e != nil {
		return e
	}
	return ce
}
func privateDirectory(path string) error {
	st, e := os.Lstat(path)
	if e != nil || !st.IsDir() || st.Mode().Perm()&0077 != 0 {
		return fault(2, "нужен отдельный приватный каталог 0700")
	}
	if x, ok := st.Sys().(*syscall.Stat_t); !ok || x.Uid != uint32(os.Geteuid()) {
		return fault(2, "каталог принадлежит другому пользователю")
	}
	return nil
}
func privateRead(path string, limit int64) ([]byte, error) {
	f, e := os.OpenFile(path, os.O_RDONLY|syscall.O_NOFOLLOW, 0)
	if e != nil {
		return nil, fault(4, "не удалось открыть файл состояния")
	}
	defer f.Close()
	st, e := f.Stat()
	if e != nil || !st.Mode().IsRegular() || st.Mode().Perm()&0077 != 0 || st.Size() > limit {
		return nil, fault(2, "неверные размер, тип или права приватного файла")
	}
	if x, ok := st.Sys().(*syscall.Stat_t); !ok || x.Uid != uint32(os.Geteuid()) {
		return nil, fault(2, "приватный файл принадлежит другому пользователю")
	}
	b, e := io.ReadAll(io.LimitReader(f, limit+1))
	if e != nil || int64(len(b)) > limit {
		return nil, fault(4, "не удалось прочитать приватный файл")
	}
	return b, nil
}
func durableParents(path string) error {
	missing := []string{}
	for current := path; ; current = filepath.Dir(current) {
		st, e := os.Stat(current)
		if e == nil {
			if !st.IsDir() {
				return fault(2, "родитель хранилища не каталог")
			}
			break
		}
		if !os.IsNotExist(e) {
			return e
		}
		missing = append(missing, current)
	}
	if e := os.MkdirAll(path, 0700); e != nil {
		return e
	}
	for _, directory := range missing {
		if e := syncDir(directory); e != nil {
			return e
		}
		if e := syncDir(filepath.Dir(directory)); e != nil {
			return e
		}
	}
	return nil
}
func Init(root string) (*Store, error) {
	if !filepath.IsAbs(root) || filepath.Clean(root) != root {
		return nil, fault(2, "нужен абсолютный путь хранилища")
	}
	if e := durableParents(filepath.Dir(root)); e != nil {
		return nil, e
	}
	if e := os.Mkdir(root, 0700); e != nil {
		return nil, fault(3, "каталог хранилища уже существует или недоступен")
	}
	s := &Store{root: root}
	for _, name := range []string{"generations", "objects", "staging", "cache"} {
		if e := os.Mkdir(filepath.Join(root, name), 0700); e != nil {
			return nil, e
		}
	}
	owner, e := nonce()
	if e != nil {
		return nil, e
	}
	r := Record{Version: 1, Installation: owner, Protection: "disabled"}
	if e = s.save(&r); e != nil {
		return nil, e
	}
	if e = syncDir(filepath.Dir(root)); e != nil {
		return nil, e
	}
	return s, nil
}
func Open(root string) (*Store, error) {
	if !filepath.IsAbs(root) || filepath.Clean(root) != root {
		return nil, fault(2, "нужен абсолютный путь хранилища")
	}
	if e := privateDirectory(root); e != nil {
		return nil, e
	}
	for _, name := range []string{"generations", "objects", "staging", "cache"} {
		if e := privateDirectory(filepath.Join(root, name)); e != nil {
			return nil, e
		}
	}
	return &Store{root: root}, nil
}
func validateRecord(r Record) error {
	if r.Version != 1 || !idPattern.MatchString(r.Installation) {
		return fault(2, "неподдержанная схема или повреждённое состояние")
	}
	for _, id := range []string{r.Desired, r.Active, r.Previous} {
		if id != "" && !idPattern.MatchString(id) {
			return fault(2, "неверная ссылка на поколение")
		}
	}
	if r.Protection != "disabled" && r.Protection != "active" && r.Protection != "hold" && r.Protection != "unknown" {
		return fault(2, "неверное состояние защиты")
	}
	if r.Enabled == (r.Protection == "disabled") {
		return fault(2, "противоречивое состояние защиты")
	}
	if r.Desired == "" && r.Revision != 0 {
		return fault(2, "утрачено желаемое поколение")
	}
	if r.Active != "" && r.Previous == r.Active {
		return fault(2, "дублируется предыдущее поколение")
	}
	if j := r.Pending; j != nil {
		if !r.Enabled || !idPattern.MatchString(j.ID) || (j.Kind != "apply" && j.Kind != "recover") {
			return fault(2, "неверный журнал операции")
		}
		if j.Kind == "apply" {
			if !idPattern.MatchString(j.Target) || j.Target != r.Desired || j.Base != r.Active {
				return fault(2, "журнал не соответствует поколениям")
			}
			switch j.Phase {
			case "prepared", "guarded", "switching", "verifying", "rolling_back":
			default:
				return fault(2, "неизвестная фаза журнала")
			}
		} else if j.Phase != "recovering" {
			return fault(2, "неизвестная фаза восстановления")
		}
	}
	if r.Last != nil && (!idPattern.MatchString(r.Last.ID) || (r.Last.Result != "committed" && r.Last.Result != "rolled_back" && r.Last.Result != "degraded" && r.Last.Result != "recovered")) {
		return fault(2, "неверный результат операции")
	}
	return nil
}
func (s *Store) read() (Record, error) {
	var r Record
	b, e := privateRead(filepath.Join(s.root, "state.json"), 1<<20)
	if e != nil {
		return r, e
	}
	if e = routing.DecodeObject(b, &r); e != nil {
		return r, fault(2, "повреждён JSON состояния")
	}
	return r, validateRecord(r)
}
func (s *Store) save(r *Record) error {
	if e := validateRecord(*r); e != nil {
		return e
	}
	r.Sequence++
	f, e := os.CreateTemp(s.root, "state-*.tmp")
	if e != nil {
		return e
	}
	name := f.Name()
	defer f.Close()
	defer os.Remove(name)
	if e = s.writeCheckpoint("created", *r, false); e != nil {
		return e
	}
	if e = f.Chmod(0600); e == nil {
		_, e = f.Write(encode(r))
	}
	if e == nil {
		e = s.writeCheckpoint("written", *r, false)
	}
	if e == nil {
		e = f.Sync()
	}
	if e == nil {
		e = s.writeCheckpoint("file-synced", *r, false)
	}
	ce := f.Close()
	if e != nil {
		return e
	}
	if ce != nil {
		return ce
	}
	if e = s.writeCheckpoint("closed", *r, false); e != nil {
		return e
	}
	if e = os.Rename(name, filepath.Join(s.root, "state.json")); e != nil {
		return e
	}
	if e = s.writeCheckpoint("renamed", *r, true); e != nil {
		return e
	}
	if s.afterWrite != nil {
		if e = s.afterWrite(); e != nil {
			return fault(5, "долговечность записи не подтверждена; нужна сверка состояния")
		}
	}
	if e = syncDir(s.root); e != nil {
		return fault(5, "долговечность записи не подтверждена; нужна сверка состояния")
	}
	return s.writeCheckpoint("directory-synced", *r, true)
}
func (s *Store) writeCheckpoint(step string, r Record, published bool) error {
	if s.writeStep == nil {
		return nil
	}
	if e := s.writeStep(step, r); e != nil {
		if published {
			return fault(5, "долговечность записи не подтверждена; нужна сверка состояния")
		}
		return fault(4, "запись состояния прервана до публикации")
	}
	return nil
}
func (s *Store) locked(fn func() error) error {
	if e := privateDirectory(s.root); e != nil {
		return e
	}
	f, e := os.OpenFile(filepath.Join(s.root, "operation.lock"), os.O_CREATE|os.O_RDWR|syscall.O_NOFOLLOW, 0600)
	if e != nil {
		return e
	}
	defer f.Close()
	st, e := f.Stat()
	if e != nil || !st.Mode().IsRegular() || st.Mode().Perm()&0077 != 0 {
		return fault(2, "неверный файл блокировки")
	}
	if e = syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); e != nil {
		return ErrBusy
	}
	defer syscall.Flock(int(f.Fd()), syscall.LOCK_UN)
	return fn()
}
func (s *Store) Status() (Snapshot, error) {
	r, e := s.read()
	return Snapshot{Record: r, Mode: "persistent-metadata-only", ReadyToApply: false, RuntimeVerified: false}, e
}

// WithRecord serializes trusted platform configuration with stage/apply/recover.
// The callback receives a copy and cannot commit journal changes through it.
func (s *Store) WithRecord(fn func(Record) error) error {
	return s.locked(func() error {
		r, e := s.read()
		if e != nil {
			return e
		}
		return fn(r)
	})
}

// Guarded lets a trusted platform close forwarding even if the journal cannot
// be decoded. It shares the writer lock but never edits the journal itself.
func (s *Store) Guarded(fn func() error) error { return s.locked(fn) }
func allowedArtifact(name string) bool {
	return name == "mihomo.yaml" || name == "model.json" || name == "plan.json" || name == "manifest.json" || providerPattern.MatchString(name)
}
func (s *Store) generation(id, owner string) (Manifest, error) {
	var m Manifest
	if !idPattern.MatchString(id) {
		return m, fault(2, "неверный ID поколения")
	}
	dir := filepath.Join(s.root, "generations", id)
	if e := privateDirectory(dir); e != nil {
		return m, e
	}
	b, e := privateRead(filepath.Join(dir, "generation.json"), 1<<20)
	if e != nil {
		return m, e
	}
	if e = routing.DecodeObject(b, &m); e != nil {
		return m, fault(2, "повреждён manifest поколения")
	}
	if (m.Version != 1 && m.Version != 2) || (m.Version == 2) != (m.Files["egress.json"] != "") || m.Installation != owner || m.ID != id || m.Revision == 0 || !idPattern.MatchString(m.CredentialRevision) || !sumPattern.MatchString(m.EngineSHA256) || !buildPattern.MatchString(m.EngineBuild) || len(m.Files) == 0 || len(m.Files) > 261 {
		return m, fault(2, "неверный manifest поколения")
	}
	for _, required := range []string{"mihomo.yaml", "model.json", "plan.json", "manifest.json"} {
		if m.Files[required] == "" {
			return m, fault(2, "неполное поколение")
		}
	}
	for name, sum := range m.Files {
		if (!allowedArtifact(name) && name != "egress.json") || !sumPattern.MatchString(sum) {
			return m, fault(2, "неверный путь или digest поколения")
		}
		b, e := privateRead(filepath.Join(dir, "engine", name), 8<<20)
		if e != nil {
			return m, e
		}
		if digest(b) != sum {
			return m, fault(2, "артефакт поколения изменён")
		}
	}
	object := filepath.Join(s.root, "objects", m.EngineSHA256)
	if e = privateDirectory(object); e != nil {
		return m, e
	}
	objectFile, link := filepath.Join(object, "mihomo"), filepath.Join(dir, "bin/mihomo")
	a, e := os.Lstat(objectFile)
	if e != nil {
		return m, e
	}
	bInfo, e := os.Lstat(link)
	if e != nil || !os.SameFile(a, bInfo) || !a.Mode().IsRegular() || a.Mode().Perm() != 0500 {
		return m, fault(2, "поколение не связано с проверенным движком")
	}
	if e = verifyEngine(objectFile, m.EngineSHA256); e != nil {
		return m, e
	}
	return m, nil
}
func verifyEngine(path, sum string) error {
	f, e := os.OpenFile(path, os.O_RDONLY|syscall.O_NOFOLLOW, 0)
	if e != nil {
		return fault(4, "движок недоступен")
	}
	defer f.Close()
	st, e := f.Stat()
	if e != nil || !st.Mode().IsRegular() || st.Size() > 80<<20 {
		return fault(2, "неверный файл движка")
	}
	h := sha256.New()
	_, e = io.Copy(h, io.LimitReader(f, (80<<20)+1))
	if e != nil || hex.EncodeToString(h.Sum(nil)) != sum {
		return fault(2, "digest движка не совпадает")
	}
	return nil
}
func (s *Store) Verify(id string) error {
	return s.locked(func() error {
		r, e := s.read()
		if e != nil {
			return e
		}
		_, e = s.generation(id, r.Installation)
		return e
	})
}
func public(m Manifest) Generation {
	return Generation{m.ID, m.Revision, m.CredentialRevision, m.EngineSHA256, m.EngineBuild}
}

type Input struct {
	// Called under the writer lock before making the candidate desired.
	// It may only checkpoint the ID in an independent journal.
	BeforePublish                             func(string) error
	restoreCandidate                          string
	Bundle, Engine, EngineSHA256, EngineBuild string
	ExpectedRevision                          uint64
	ExpectedSequence                          uint64
	ExitPolicy                                []byte
}
type compilerManifest struct {
	Version   int               `json:"manifest_version"`
	Mode      string            `json:"mode"`
	Ready     bool              `json:"ready_to_apply"`
	Candidate string            `json:"candidate_hash"`
	Compiler  string            `json:"compiler_version"`
	Engine    string            `json:"engine_version"`
	Files     map[string]string `json:"artifact_sha256"`
}

func (s *Store) Stage(in Input) (Generation, error) {
	return s.stage(in, "")
}

// StagePrevious clones the last known-good generation into a new revision.
// Selecting and verifying it under the writer lock excludes concurrent prune
// and prevents a stale rollback from discarding a newly staged candidate.
func (s *Store) StagePrevious(id string, expected uint64) (Generation, error) {
	if !idPattern.MatchString(id) {
		return Generation{}, fault(2, "нужно указать ID предыдущего поколения")
	}
	return s.stage(Input{ExpectedRevision: expected}, id)
}

// StageRestore handles both a live candidate and a candidate that failed
// activation. In the latter case the backend already restored the base but
// desired still references the failed generation. Never supersede a new edit.
func (s *Store) StageRestore(base, candidate string, expected, sequence uint64, checkpoint func(string) error) (Generation, error) {
	if !idPattern.MatchString(base) || !idPattern.MatchString(candidate) || base == candidate || sequence == 0 || checkpoint == nil {
		return Generation{}, fault(2, "неверная привязка отката")
	}
	return s.stage(Input{ExpectedRevision: expected, ExpectedSequence: sequence, BeforePublish: checkpoint, restoreCandidate: candidate}, base)
}

func (s *Store) stage(in Input, previous string) (Generation, error) {
	var result Generation
	e := s.locked(func() error {
		r, e := s.read()
		if e != nil {
			return e
		}
		if r.Revision != in.ExpectedRevision || (in.ExpectedSequence != 0 && in.ExpectedSequence != r.Sequence) || r.Pending != nil {
			return fault(3, "устаревшая revision или незавершённая операция")
		}
		if r.Revision == ^uint64(0) {
			return fault(3, "исчерпаны revision")
		}
		if previous != "" && s.Revoked(previous) || previous == "" && s.Revoked(r.Active) {
			return fault(3, "Отозванный путь нельзя вернуть или копировать. Используйте откат к безопасной версии.")
		}
		if previous != "" {
			if in.restoreCandidate != "" {
				if r.Desired != in.restoreCandidate || !r.Enabled || r.Protection != "active" ||
					(r.Active != previous && (r.Active != r.Desired || r.Previous != previous)) {
					return fault(3, "состояние изменилось перед откатом")
				}
			} else if previous != r.Previous || r.Active == "" || r.Desired != r.Active {
				return fault(3, "предыдущее поколение изменилось или есть кандидат")
			}
			m, err := s.generation(previous, r.Installation)
			if err != nil {
				return err
			}
			in.EngineBuild, in.EngineSHA256 = m.EngineBuild, m.EngineSHA256
			in.Engine = filepath.Join(s.root, "objects", m.EngineSHA256, "mihomo")
			in.Bundle = filepath.Join(s.root, "generations", previous, "engine")
		}
		if in.ExitPolicy == nil {
			base := previous
			if base == "" {
				base = r.Active
				if base == "" {
					base = r.Desired
				}
			}
			if base != "" {
				in.ExitPolicy, e = ExitPolicy(s.root, base, r.Installation)
				if e != nil {
					return e
				}
			}
		}
		if len(in.ExitPolicy) > 8192 {
			return fault(2, "слишком большая политика выходов")
		}
		if !sumPattern.MatchString(in.EngineSHA256) || !buildPattern.MatchString(in.EngineBuild) {
			return fault(2, "нужны SHA256 и версия движка")
		}
		if e = privateDirectory(in.Bundle); e != nil {
			return e
		}
		data, e := privateRead(filepath.Join(in.Bundle, "manifest.json"), 1<<20)
		if e != nil {
			return e
		}
		var source compilerManifest
		if e = routing.DecodeObject(data, &source); e != nil {
			return fault(2, "неверный manifest входного bundle")
		}
		if source.Version != 1 || source.Mode != "offline" || source.Ready || source.Compiler != routing.CompilerVersion || source.Engine != routing.EngineVersion || !sumPattern.MatchString(source.Candidate) || len(source.Files) > 259 {
			return fault(2, "неподдержанный входной bundle")
		}
		payload := map[string][]byte{"manifest.json": data}
		size := int64(len(data))
		for name, sum := range source.Files {
			if name == "manifest.json" || !allowedArtifact(name) || !sumPattern.MatchString(sum) {
				return fault(2, "неподдержанный артефакт bundle")
			}
			if strings.HasPrefix(name, "lists/") {
				if e = privateDirectory(filepath.Join(in.Bundle, "lists")); e != nil {
					return e
				}
			}
			b, e := privateRead(filepath.Join(in.Bundle, name), 8<<20)
			if e != nil {
				return e
			}
			if digest(b) != sum {
				return fault(2, "входной bundle изменён")
			}
			size += int64(len(b))
			if size > maxBundleBytes {
				return fault(2, "bundle превышает лимит")
			}
			payload[name] = b
		}
		for _, required := range []string{"mihomo.yaml", "model.json", "plan.json"} {
			if payload[required] == nil {
				return fault(2, "неполный входной bundle")
			}
		}
		if _, e = routing.ReadPreviousPlan(payload["plan.json"]); e != nil {
			return fault(2, "неверный offline plan")
		}
		if e = verifyEngine(in.Engine, in.EngineSHA256); e != nil {
			return e
		}
		engineStat, e := os.Stat(in.Engine)
		if e != nil {
			return e
		}
		engineDir := filepath.Join(s.root, "objects", in.EngineSHA256)
		_, engineExistsErr := os.Lstat(engineDir)
		if engineExistsErr != nil && !os.IsNotExist(engineExistsErr) {
			return engineExistsErr
		}
		needed := size + reserveBytes + (1 << 20)
		if os.IsNotExist(engineExistsErr) {
			needed += engineStat.Size()
		}
		var disk syscall.Statfs_t
		if e = syscall.Statfs(s.root, &disk); e != nil {
			return e
		}
		if uint64(disk.Bavail)*uint64(disk.Bsize) < uint64(needed) {
			return fault(4, "недостаточно места для staging и запаса")
		}
		if os.IsNotExist(engineExistsErr) {
			temp, e := os.MkdirTemp(filepath.Join(s.root, "staging"), "engine-")
			if e != nil {
				return e
			}
			defer os.RemoveAll(temp)
			src, e := os.OpenFile(in.Engine, os.O_RDONLY|syscall.O_NOFOLLOW, 0)
			if e != nil {
				return e
			}
			dst, e := os.OpenFile(filepath.Join(temp, "mihomo"), os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0500)
			if e != nil {
				src.Close()
				return e
			}
			_, e = io.Copy(dst, io.LimitReader(src, (80<<20)+1))
			src.Close()
			if e == nil {
				e = dst.Sync()
			}
			ce := dst.Close()
			if e != nil {
				return e
			}
			if ce != nil {
				return ce
			}
			if e = verifyEngine(filepath.Join(temp, "mihomo"), in.EngineSHA256); e != nil {
				return e
			}
			if e = syncDir(temp); e != nil {
				return e
			}
			if e = os.Rename(temp, engineDir); e != nil {
				return e
			}
			if e = syncDir(filepath.Join(s.root, "objects")); e != nil {
				return e
			}
		} else {
			info, e := os.Lstat(filepath.Join(engineDir, "mihomo"))
			if e != nil || !info.Mode().IsRegular() || info.Mode().Perm() != 0500 {
				return fault(2, "неверные права объекта движка")
			}
			if e = privateDirectory(engineDir); e != nil {
				return e
			}
			if e = verifyEngine(filepath.Join(engineDir, "mihomo"), in.EngineSHA256); e != nil {
				return e
			}
		}
		id, e := nonce()
		if e != nil {
			return e
		}
		credentialRevision, e := nonce()
		if e != nil {
			return e
		}
		m := Manifest{1, r.Installation, id, r.Revision + 1, credentialRevision, stamp(), in.EngineSHA256, in.EngineBuild, map[string]string{}}
		if len(in.ExitPolicy) > 0 {
			m.Version = 2
			payload["egress.json"] = in.ExitPolicy
		}
		temp, e := os.MkdirTemp(filepath.Join(s.root, "staging"), "generation-")
		if e != nil {
			return e
		}
		defer os.RemoveAll(temp)
		for _, name := range []string{"bin", "engine", "engine/lists", "engine/run"} {
			if e = os.Mkdir(filepath.Join(temp, name), 0700); e != nil {
				return e
			}
		}
		for name, b := range payload {
			if e = writeFile(filepath.Join(temp, "engine", name), b, 0600); e != nil {
				return e
			}
			m.Files[name] = digest(b)
		}
		if e = os.Link(filepath.Join(engineDir, "mihomo"), filepath.Join(temp, "bin/mihomo")); e != nil {
			return e
		}
		if e = writeFile(filepath.Join(temp, "generation.json"), encode(m), 0600); e != nil {
			return e
		}
		for _, name := range []string{"bin", "engine/lists", "engine/run", "engine", ""} {
			if e = syncDir(filepath.Join(temp, name)); e != nil {
				return e
			}
		}
		final := filepath.Join(s.root, "generations", id)
		if e = os.Rename(temp, final); e != nil {
			return e
		}
		if e = syncDir(filepath.Join(s.root, "generations")); e != nil {
			return e
		}
		if in.BeforePublish != nil {
			if e = in.BeforePublish(id); e != nil {
				return e
			}
		}
		r.Revision++
		r.Desired = id
		if e = s.save(&r); e != nil {
			return e
		}
		result = public(m)
		return nil
	})
	return result, e
}
func (s *Store) Prune() ([]string, error) {
	removed := []string{}
	e := s.locked(func() error {
		r, e := s.read()
		if e != nil {
			return e
		}
		keep := map[string]bool{r.Desired: true, r.Active: true, r.Previous: true}
		if r.Pending != nil {
			keep[r.Pending.Target] = true
			keep[r.Pending.Base] = true
		}
		entries, e := os.ReadDir(filepath.Join(s.root, "generations"))
		if e != nil {
			return e
		}
		for _, entry := range entries {
			if !idPattern.MatchString(entry.Name()) || !entry.IsDir() {
				return fault(2, "неизвестный объект в хранилище поколений")
			}
			if !keep[entry.Name()] {
				data, e := privateRead(filepath.Join(s.root, "generations", entry.Name(), "generation.json"), 1<<20)
				if e != nil {
					return e
				}
				var owner Manifest
				if e = routing.DecodeObject(data, &owner); e != nil || owner.Installation != r.Installation || owner.ID != entry.Name() {
					return fault(3, "чужое или повреждённое поколение не удалено")
				}
				if e = os.RemoveAll(filepath.Join(s.root, "generations", entry.Name())); e != nil {
					return e
				}
				removed = append(removed, entry.Name())
			}
		}
		if e = syncDir(filepath.Join(s.root, "generations")); e != nil {
			return e
		}
		objects, e := os.ReadDir(filepath.Join(s.root, "objects"))
		if e != nil {
			return e
		}
		for _, entry := range objects {
			if !sumPattern.MatchString(entry.Name()) || !entry.IsDir() {
				return fault(2, "неизвестный объект движка")
			}
			dir := filepath.Join(s.root, "objects", entry.Name())
			if e = privateDirectory(dir); e != nil {
				return e
			}
			content, e := os.ReadDir(dir)
			if e != nil || len(content) != 1 || content[0].Name() != "mihomo" {
				return fault(3, "неизвестные данные внутри объекта движка")
			}
			p := filepath.Join(dir, "mihomo")
			st, e := os.Lstat(p)
			if e != nil {
				return e
			}
			if x, ok := st.Sys().(*syscall.Stat_t); ok && x.Nlink == 1 {
				if e = verifyEngine(p, entry.Name()); e != nil {
					return e
				}
				if e = os.RemoveAll(filepath.Dir(p)); e != nil {
					return e
				}
			}
		}
		sort.Strings(removed)
		return syncDir(filepath.Join(s.root, "objects"))
	})
	return removed, e
}

// RetirePrevious prevents StagePrevious from reviving an explicitly withdrawn
// path. Only detach a matching predecessor after a byte-identical restore.
func (s *Store) RetirePrevious(active, previous, original string) error {
	return s.locked(func() error {
		r, e := s.read()
		if e != nil {
			return e
		}
		if r.Pending != nil || !r.Enabled || r.Protection != "active" || r.Desired != active || r.Active != active || active == "" || previous == "" || previous == original {
			return fault(3, "проверьте активный маршрут перед отзывом")
		}
		if r.Previous == "" {
			return nil
		}
		if r.Previous != previous && r.Previous != original {
			return fault(3, "изменился предыдущий маршрут")
		}
		a, e := s.generation(active, r.Installation)
		if e != nil {
			return e
		}
		b, e := s.generation(original, r.Installation)
		if e != nil || a.EngineSHA256 != b.EngineSHA256 || !maps.Equal(a.Files, b.Files) {
			return fault(3, "восстановленный профиль отличается от исходного")
		}
		withdrawn, e := s.generation(previous, r.Installation)
		if e != nil || withdrawn.Revision <= b.Revision || withdrawn.Revision >= a.Revision {
			return fault(3, "нарушен порядок исходной, отзываемой и восстановленной версий")
		}
		// A failed candidate never became active. Restoring a clone of
		// the still-active base leaves the safe base itself as predecessor.
		if r.Previous == original {
			return nil
		}
		r.Previous = ""
		return s.save(&r)
	})
}
