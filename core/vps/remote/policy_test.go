package remote

import (
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"
	"warren/core/recovery"
)

func TestSchedule(t *testing.T) {
	p := defaults(true)
	today := time.Date(2027, 1, 1, 3, 0, 0, 0, time.UTC)
	last := Snapshot{Created: today.Add(-time.Hour).Unix(), Stamp: "base"}
	var s schedule
	if s.due(p, today.Add(-time.Second), last, "base") || !s.due(p, today, last, "base") {
		t.Fatal("slot")
	}
	last.Created = today.Unix()
	if s.due(p, today, last, "new") || s.due(p, today.Add(14*time.Minute), last, "newer") || s.due(p, today.Add(16*time.Minute), last, "newer") || !s.due(p, today.Add(29*time.Minute), last, "newer") {
		t.Fatal("debounce")
	}
	if s.due(p, today, last, "base") {
		t.Fatal("reverted")
	}
	last.Expected = 1
	if s.due(p, today.Add(14*time.Minute), last, "base") || !s.due(p, today.Add(15*time.Minute), last, "base") {
		t.Fatal("retry")
	}
	p.Daily = false
	p.Changes = false
	if s.due(p, today.Add(2*time.Hour), last, "other") {
		t.Fatal("disabled")
	}
	p.At = "24:61"
	if p.valid() {
		t.Fatal("bad time")
	}
	p = defaults(false)
	p.Days = 0
	if p.valid() {
		t.Fatal("unsafe")
	}
}
func TestRetentionGraph(t *testing.T) {
	p := defaults(true)
	p.Days = 1
	p.Weeks = 1
	p.Months = 1
	p.Updates = 1
	now := time.Date(2027, 1, 2, 16, 0, 0, 0, time.UTC)
	all := []version{
		{name: "a", infra: "ia", asset: "shared", at: now},
		{name: "b", infra: "ib", asset: "shared", at: now.Add(-time.Minute)},
		{name: "c", infra: "ic", asset: "shared", at: now.Add(-2 * time.Minute)},
		{name: "d", infra: "id", asset: "old", at: now.AddDate(0, -1, 0), update: true},
		{name: "e", infra: "ie", asset: "old", at: now.AddDate(0, -2, 0), update: true},
	}
	sizes := map[string]int64{"a": 1 << 20, "b": 1 << 20, "c": 1 << 20, "d": 1 << 20, "e": 1 << 20, "shared": 10 << 20, "old": 2 << 20, "rights": 20}
	protected := map[string]bool{"a": true, "b": true}
	drop, deps := retentionPlan(p, all, sizes, protected)
	if !slices.Equal(drop, []string{"e", "c"}) || !slices.Equal(deps, []string{"ie", "ic"}) {
		t.Fatal(drop, deps)
	}
	p.Months = 3
	drop, deps = retentionPlan(p, all, sizes, protected)
	if len(drop) != 1 || drop[0] != "c" || len(deps) != 1 {
		t.Fatal("months", drop, deps)
	}
	p.Limit = 1
	drop, deps = retentionPlan(p, all, sizes, protected)
	if len(drop) != 3 || !slices.Contains(deps, "old") || slices.Contains(deps, "shared") || slices.Contains(deps, "rights") {
		t.Fatal("quota", drop, deps)
	}
}
func TestImportAndPruneGuards(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, "archives")
	tmp := filepath.Join(root, "stage")
	os.Mkdir(tmp, 0700)
	if e := publishImport(tmp, dir); e != nil {
		t.Fatal(e)
	}
	v := recovery.Vault{Dir: dir, Key: recovery.NewKey()}
	p := defaults(true)
	p.Prune = true
	var current string
	for i := 0; i < 4; i++ {
		current, _ = v.Save("router", []byte("bad"))
	}
	if e := prune(v, p, Snapshot{Name: current, Expected: 1}); e != nil {
		t.Fatal(e)
	}
	if e := prune(v, p, Snapshot{Name: current}); e == nil {
		t.Fatal("invalid graph")
	}
	os.Mkdir(tmp, 0700)
	if publishImport(tmp, dir) == nil {
		t.Fatal("overwrite")
	}
	if names, _ := v.List("router"); len(names) != 4 {
		t.Fatal("lost versions")
	}
}
