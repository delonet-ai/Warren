package maintenance

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"regexp"
	"strings"
	"time"
)

const repo = "delonet-ai/Warren"
const releasesURL = "https://api.github.com/repos/" + repo + "/releases?per_page=100"
const assetBase = "https://github.com/" + repo + "/releases/download/"
const jobPath = "/tmp/warren-maint/release.json"
const jobLock = "/tmp/warren-maint/release.lock"
const onlinePackage = "/tmp/warren-maint/github.wup"

var releaseTag = regexp.MustCompile(`^w2-(beta-)?[0-9]{8}-[0-9]{2}$`)
var shaPattern = regexp.MustCompile(`^[0-9a-f]{64}$`)
var unavailable = errors.New("GitHub недоступен или загрузка прервана. Повторите попытку")
var incompatible = errors.New("выпуск несовместим с установленным Mihomo или платформой")
var invalidRelease = errors.New("не совпадают подпись, версия, канал или состав выпуска")
var backupFailed = errors.New("копию подтвердить не удалось. Проверьте локальное хранилище и состояние VPS")

type release struct {
	Tag    string `json:"tag_name"`
	Notes  string `json:"body"`
	Draft  bool   `json:"draft"`
	Beta   bool   `json:"prerelease"`
	Assets []struct {
		Name  string
		Size  int64
		State string
	}
}
type Version struct {
	Tag, Notes string
	Size       int64
}
type ReleaseJob struct {
	Phase, Channel, Message, Hash, Archive, Build string
	Versions                                      []Version
}

func allowedDownload(r *http.Request, via []*http.Request) error {
	if len(via) > 4 || r.URL.Scheme != "https" || r.URL.User != nil {
		return unavailable
	}
	switch r.URL.Host {
	case "github.com", "release-assets.githubusercontent.com", "objects.githubusercontent.com":
		return nil
	}
	return unavailable
}

type getter func(context.Context, string, int64) ([]byte, error)

func github(ctx context.Context, url string, max int64) ([]byte, error) {
	req, e := http.NewRequestWithContext(ctx, "GET", url, nil)
	if e != nil {
		return nil, unavailable
	}
	req.Header.Set("User-Agent", "Warren-OpenWrt/2")
	client := http.Client{CheckRedirect: allowedDownload}
	resp, e := client.Do(req)
	if e != nil {
		return nil, unavailable
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 || resp.ContentLength > max {
		return nil, unavailable
	}
	data, e := io.ReadAll(io.LimitReader(resp.Body, max+1))
	if e != nil || len(data) == 0 || int64(len(data)) > max {
		return nil, unavailable
	}
	return data, nil
}

func catalog(ctx context.Context, get getter, channel string) ([]Version, error) {
	if channel != "stable" && channel != "beta" {
		return nil, bad
	}
	data, e := get(ctx, releasesURL, 4<<20)
	if e != nil {
		return nil, e
	}
	var list []release
	if json.Unmarshal(data, &list) != nil || list == nil {
		return nil, unavailable
	}
	var out []Version
	for _, v := range list {
		if v.Draft || v.Beta != (channel == "beta") || !releaseTag.MatchString(v.Tag) || strings.HasPrefix(v.Tag, "w2-beta-") != v.Beta {
			continue
		}
		for _, a := range v.Assets {
			if a.Name != "warren2.wup" || a.State != "uploaded" || a.Size <= 64 || a.Size > MaxSize {
				continue
			}
			notes := []rune(strings.TrimSpace(v.Notes))
			if len(notes) > 512 {
				notes = append(notes[:512], '…')
			}
			out = append(out, Version{v.Tag, string(notes), a.Size})
			break
		}
		if len(out) == 5 {
			break
		}
	}
	return out, nil
}
func (d Device) compatible(b Bundle) bool {
	// Accept older signed files only via the offline uploader.
	if b.Engine == "" {
		return true
	}
	if b.Line != 2 || !shaPattern.MatchString(b.Engine) {
		return false
	}
	engine, e := d.read("/etc/warren/routing-generations/objects/"+b.Engine+"/mihomo", 96<<20)
	return e == nil && digest(engine) == b.Engine
}
func (d Device) discover(ctx context.Context, get getter, s state, j *ReleaseJob) error {
	versions, e := catalog(ctx, get, j.Channel)
	if e != nil {
		return e
	}
	j.Versions = versions
	if len(versions) == 0 {
		j.Phase = "empty"
		j.Message = "В этом канале нет выпусков Warren 2."
		return nil
	}
	v := versions[0]
	if v.Tag == s.Current {
		j.Phase = "current"
		j.Message = "Этот выпуск уже установлен."
		return nil
	}
	data, e := get(ctx, assetBase+v.Tag+"/warren2.wup", v.Size)
	if e != nil || int64(len(data)) != v.Size {
		return unavailable
	}
	pub, e := d.read(home+"/public", 32)
	if e != nil {
		return invalidRelease
	}
	b, e := verify(data, pub)
	if e != nil || b.Line != 2 || b.Build != v.Tag || b.Engine == "" || len(b.Files[aclPath]) == 0 {
		return invalidRelease
	}
	if b.Number <= s.Number {
		j.Phase = "current"
		j.Message = "В канале нет более новой сборки."
		return nil
	}
	if !d.compatible(b) {
		return incompatible
	}
	if atomic(d.path(onlinePackage), data, 0600) != nil {
		return bad
	}
	j.Build = b.Build
	j.Hash = digest(data)
	j.Phase = "ready"
	j.Message = "Подпись, версия и совместимость проверены."
	return nil
}
func (d Device) saveJob(j ReleaseJob) error {
	data, e := json.Marshal(j)
	if e != nil {
		return bad
	}
	return atomic(d.path(jobPath), data, 0600)
}
func (d Device) job() ReleaseJob {
	var j ReleaseJob
	if b, e := d.read(jobPath, 64<<10); e == nil && json.Unmarshal(b, &j) == nil {
		return j
	}
	return ReleaseJob{}
}
func (j ReleaseJob) busy() bool {
	return j.Phase == "checking" || j.Phase == "saving" || j.Phase == "installing"
}

// procd watches this queue independently of the browser session. Do not
// block the rollback clock on DNS, GitHub, or an SSH archive operation.
func (d Device) queue(op, hash string, s state) (Result, error) {
	j := d.job()
	if s.Trial != "" || d.line() != 2 || j.busy() {
		return Result{}, conflict
	}
	switch op {
	case "stable", "beta":
		j = ReleaseJob{Phase: "checking", Channel: op}
	case "upgrade-file":
		if !shaPattern.MatchString(hash) {
			return Result{}, bad
		}
		data, e := d.read(upload, MaxSize)
		if e != nil || digest(data) != hash {
			return Result{}, conflict
		}
		pub, e := d.read(home+"/public", 32)
		if e != nil {
			return Result{}, bad
		}
		b, e := verify(data, pub)
		if e != nil || b.Line != 2 || b.Number <= s.Number {
			return Result{}, invalidRelease
		}
		if !d.compatible(b) {
			return Result{}, incompatible
		}
		if e = atomic(d.path(onlinePackage), data, 0600); e != nil {
			return Result{}, bad
		}
		j = ReleaseJob{Phase: "saving", Channel: "file", Build: b.Build, Hash: hash, Message: "Создаём зашифрованную копию перед установкой."}
	case "upgrade":
		if j.Phase != "ready" || !shaPattern.MatchString(hash) || hash != j.Hash {
			return Result{}, conflict
		}
		j.Phase = "saving"
		j.Message = "Создаём зашифрованную копию перед установкой."
	default:
		return Result{}, bad
	}
	if err := d.saveJob(j); err != nil {
		return Result{}, err
	}
	if op == "upgrade-file" {
		_ = os.Remove(d.path(upload))
	}
	return Result{Release: &j}, nil
}
func (d Device) process(get getter, backup func() (string, error), apply func(string) Result) {
	j := d.job()
	if !j.busy() {
		return
	}
	s, e := d.load()
	if e != nil || s.Trial != "" || d.line() != 2 {
		e = conflict
	} else if j.Phase == "installing" {
		e = errors.New("установка прервалась. Проверьте текущую сборку и повторите поиск")
	} else if j.Phase == "checking" {
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
		defer cancel()
		e = d.discover(ctx, get, s, &j)
	} else {
		// An interrupted download is safe to restart. An installation is not.
		j.Phase = "installing"
		j.Message = "Создаём копию и проверяем пакет повторно."
		if d.saveJob(j) != nil {
			return
		}
		j.Archive, e = backup()
		if e != nil {
			e = backupFailed
		} else if r := apply(j.Hash); !r.OK {
			e = conflict
		} else {
			j.Phase = "installed"
			j.Message = "Пробная установка выполнена. Текущая сборка указана выше."
		}
	}
	if e != nil {
		j.Phase = "failed"
		j.Hash = ""
		j.Message = e.Error()
	}
	_ = d.saveJob(j)
}

func WatchReleases() {
	f, e := os.OpenFile(jobLock, os.O_CREATE|os.O_RDWR, 0600)
	if e != nil {
		return
	}
	defer f.Close()
	if lockWorker(f) != nil {
		return
	}
	d := Device{root: "/"}
	for {
		d.process(github, saveLocal, func(hash string) Result { return Live("install-release", hash) })
		time.Sleep(time.Second)
	}
}
