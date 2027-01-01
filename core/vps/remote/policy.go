package remote

import (
	"encoding/json"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"warren/core/lab"
	"warren/core/recovery"
)

// The scheduler uses UTC, independent of the browser and optional router tzdata.
type BackupPolicy struct {
	Daily     bool   `json:"daily"`
	At        string `json:"at"`
	Changes   bool   `json:"changes"`
	Delay     int    `json:"delay"`
	BeforeVPS bool   `json:"before_vps"`
	Prune     bool   `json:"prune"`
	Days      int    `json:"days"`
	Weeks     int    `json:"weeks"`
	Months    int    `json:"months"`
	Updates   int    `json:"updates"`
	Limit     int    `json:"limit"`
}

func defaults(local bool) BackupPolicy {
	p := BackupPolicy{Daily: true, At: "03:00", Changes: true, Delay: 15, BeforeVPS: true, Days: 7, Weeks: 4, Months: 3, Updates: 3, Limit: 256}
	if !local {
		p.Days, p.Weeks, p.Months, p.Updates, p.Limit = 30, 12, 12, 5, 0
	}
	return p
}
func (p BackupPolicy) valid() bool {
	t, e := time.Parse("15:04", p.At)
	return e == nil && t.Format("15:04") == p.At && p.Delay >= 1 && p.Delay <= 1440 && p.Days >= 1 && p.Days <= 365 && p.Weeks >= 0 && p.Weeks <= 104 && p.Months >= 0 && p.Months <= 60 && p.Updates >= 0 && p.Updates <= 64 && p.Limit >= 0 && p.Limit <= 65536
}
func policy(local bool) BackupPolicy {
	p := defaults(local)
	var saved BackupPolicy
	if loadBackupFile(policyFile(local), &saved) && saved.valid() {
		return saved
	}
	// Existing archives are never silently enrolled in automatic deletion.
	return p
}

type schedule struct {
	stamp        string
	since, retry time.Time
}

func (s *schedule) due(p BackupPolicy, now time.Time, last Snapshot, stamp string) bool {
	now = now.UTC()
	if !p.Daily && !p.Changes || now.Year() < 2024 || now.Unix() < last.Created || now.Before(s.retry) {
		return false
	}
	if last.Expected != last.Verified && now.Unix()-last.Created < 900 {
		return false
	}
	clock, _ := time.Parse("15:04", p.At)
	slot := time.Date(now.Year(), now.Month(), now.Day(), clock.Hour(), clock.Minute(), 0, 0, time.UTC)
	if now.Before(slot) {
		slot = slot.Add(-24 * time.Hour)
	}
	if p.Daily && last.Created < slot.Unix() || last.Expected != last.Verified {
		return true
	}
	if !p.Changes || last.Stamp == stamp {
		s.stamp = ""
		return false
	}
	if s.stamp != stamp || s.since.After(now) {
		s.stamp, s.since = stamp, now
	}
	return !now.Before(s.since.Add(time.Duration(p.Delay) * time.Minute))
}

type usage struct {
	Count   int    `json:"count"`
	Bytes   int64  `json:"bytes"`
	Warning string `json:"warning,omitempty"`
}

func inventory(dir string) (map[string]int64, usage, error) {
	sizes := map[string]int64{}
	var u usage
	entries, e := os.ReadDir(dir)
	if e != nil {
		return nil, u, e
	}
	for _, f := range entries {
		name := f.Name()
		kind, _, _ := strings.Cut(name, "-")
		if !recovery.ValidName(name, kind) {
			continue
		}
		st, e := f.Info()
		if e != nil || !st.Mode().IsRegular() {
			return nil, u, errCopy
		}
		sizes[name] = st.Size()
		u.Bytes += st.Size()
		if kind == "router" {
			u.Count++
		}
	}
	return sizes, u, nil
}

type version struct {
	name, infra, asset string
	at                 time.Time
	update, partial    bool
}

// Only authenticated references are eligible for collection. Unrelated files,
// unknown orphans and the entire append-only rights journal remain untouched.
func versions(v recovery.Vault, names []string) ([]version, error) {
	var all []version
	for _, name := range names {
		b, e := v.Read("router", name)
		var r RouterImage
		if e != nil || json.Unmarshal(b, &r) != nil || r.Version != 1 || len(r.Profile) == 0 {
			return nil, errCopy
		}
		at, e := time.Parse("20060102T150405Z", name[7:23])
		if e != nil {
			return nil, errCopy
		}
		x := version{name: name, at: at, update: r.Reason == "update", partial: r.Partial, infra: r.Infra}
		if r.Infra != "" || r.InfraDigest != "" {
			data, e := v.Read("infra", r.Infra)
			var n NetworkImage
			if e != nil || digest(data) != r.InfraDigest || json.Unmarshal(data, &n) != nil || n.Version != 1 || !recovery.ValidName(n.Asset, "asset") {
				return nil, errCopy
			}
			x.asset = n.Asset
		}
		all = append(all, x)
	}
	return all, nil
}

// Keep the newest representative of each calendar bucket. Charge shared files
// once, and give the two proven recovery points priority over the soft quota.
func retentionPlan(p BackupPolicy, all []version, sizes map[string]int64, protected map[string]bool) ([]string, []string) {
	keep := map[string]bool{}
	refs := map[string]int{}
	var total int64
	for _, size := range sizes {
		total += size
	}
	days, weeks, months := map[int64]bool{}, map[int64]bool{}, map[int64]bool{}
	take := func(bucket map[int64]bool, k int64, count int) bool {
		if len(bucket) >= count || bucket[k] {
			return false
		}
		bucket[k] = true
		return true
	}
	updates := 0
	for _, x := range all {
		for _, ref := range []string{x.infra, x.asset} {
			if ref != "" {
				refs[ref]++
			}
		}
		if x.partial {
			continue
		}
		day := x.at.UTC().Unix() / 86400
		year, week := x.at.ISOWeek()
		d := take(days, day, p.Days)
		w := take(weeks, int64(year*100+week), p.Weeks)
		m := take(months, int64(x.at.Year()*100+int(x.at.Month())), p.Months)
		update := x.update && updates < p.Updates
		if update {
			updates++
		}
		keep[x.name] = d || w || m || update
	}
	var drop, deps []string
	remove := func(x version) {
		drop = append(drop, x.name)
		total -= sizes[x.name]
		for _, ref := range []string{x.infra, x.asset} {
			if ref == "" {
				continue
			}
			refs[ref]--
			if refs[ref] == 0 {
				deps = append(deps, ref)
				total -= sizes[ref]
			}
		}
	}
	for i := len(all) - 1; i >= 0; i-- {
		x := all[i]
		if !keep[x.name] && !protected[x.name] {
			remove(x)
		}
	}
	for i := len(all) - 1; i >= 0 && p.Limit > 0 && total > int64(p.Limit)<<20; i-- {
		x := all[i]
		if keep[x.name] && !protected[x.name] {
			remove(x)
		}
	}
	return drop, deps
}
func prune(v recovery.Vault, p BackupPolicy, current Snapshot) error {
	if !p.Prune || current.Verified != current.Expected {
		return nil
	}
	names, e := v.List("router")
	if e != nil {
		return e
	}
	if len(names) <= 2 {
		return nil
	}
	sizes, _, e := inventory(v.Dir)
	if e != nil {
		return e
	}
	all, e := versions(v, names)
	if e != nil {
		return e
	}
	sort.SliceStable(all, func(i, j int) bool { return all[i].name == current.Name && all[j].name != current.Name })
	if all[0].name != current.Name {
		return errCopy
	}
	// A clock reset must never turn newer backups into pruning candidates.
	for _, x := range all {
		if x.at.After(all[0].at) {
			return errStale
		}
	}
	proven := map[string]bool{}
	for _, x := range all {
		if x.partial {
			continue
		}
		r, _, _, err := readSnapshot(v, x.name)
		if err == nil && lab.VerifyProfile(r.Profile) == nil {
			proven[x.name] = true
		} else if x.name == current.Name {
			return errCopy
		}
		if len(proven) == 2 {
			break
		}
	}
	if len(proven) != 2 {
		return errCopy
	}
	drop, deps := retentionPlan(p, all, sizes, proven)
	// Order is significant on power loss. Never unlink dependencies before
	// every referring router has been removed and the directory synced.
	if len(drop) == 0 {
		return nil
	}
	dir, e := os.Open(v.Dir)
	if e != nil {
		return e
	}
	defer dir.Close()
	for _, list := range [][]string{drop, deps} {
		for _, name := range list {
			if os.Remove(filepath.Join(v.Dir, name)) != nil {
				return recovery.ErrShare
			}
		}
		if dir.Sync() != nil {
			return recovery.ErrShare
		}
	}
	return nil
}
func updateUsage(v recovery.Vault, p BackupPolicy, report Snapshot) {
	err := prune(v, p, report)
	_, u, e := inventory(v.Dir)
	if e != nil || err != nil {
		u.Warning = "Очистка приостановлена. Проверьте целостность копий и доступ к папке."
	} else if p.Prune && p.Limit > 0 && u.Bytes > int64(p.Limit)<<20 {
		u.Warning = "Лимит превышен. Защищённые версии и историю прав удалить нельзя."
	}
	_ = saveBackupFile("usage.json", u)
}

func policyFile(local bool) string {
	if local {
		return "policy-local.json"
	}
	return "policy-smb.json"
}
func hasPolicy(local bool) bool {
	_, e := os.Lstat(filepath.Join(backupHome, policyFile(local)))
	return !os.IsNotExist(e)
}
func savePolicy(local bool, p BackupPolicy) error {
	if !p.valid() {
		return errTarget
	}
	return saveBackupFile(policyFile(local), p)
}
func resetSummary() {
	_ = saveBackupFile("full.json", Snapshot{})
	_ = saveBackupFile("usage.json", usage{})
}

func snapshotBeforeVPS(v recovery.Vault) error {
	if e := writeBackup(v, "vps"); e != nil {
		return e
	}
	var last Snapshot
	if !loadBackupFile("last.json", &last) || last.Expected != last.Verified {
		return errCopy
	}
	return nil
}

// Emergency recovery, revocation and rollback must work even when the old
// server is gone. Ordinary planned changes use the same lock as backup jobs.
func protectChange(op string) error {
	switch op {
	case "prepare", "rotate", "publish", "activate", "finalize", "pause", "remove", "forget":
	default:
		return nil
	}
	var cfg recovery.Share
	if _, err := os.Lstat(filepath.Join(backupHome, "share.json")); os.IsNotExist(err) {
		return nil
	}
	if !loadBackupFile("share.json", &cfg) || !cfg.Valid() {
		return recovery.ErrShare
	}
	if !policy(cfg.Local).BeforeVPS {
		return nil
	}
	return cfg.With(snapshotBeforeVPS)
}
