package lab

import (
	"context"
	"crypto/sha256"
	"fmt"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"warren/core/routing"
	"warren/core/state"
)

// The active lists live in their immutable generation. Keep check times
// separately so an unchanged or failed download survives a reboot without
// creating another generation or restarting Mihomo.
type feedAttempt struct {
	At     int64  `json:"at"`
	Result string `json:"result"`
}

type feedHistory struct {
	Attempts map[string]feedAttempt `json:"attempts"`
}

func (f subscription) checkKey() string {
	// Reassigning a list or changing its interval does not reset the clock.
	return fmt.Sprintf("%x", sha256.Sum256(pretty([]any{f.ID, f.Source, f.URL, f.Updated})))
}

func (p *PersistentBackend) feedHistory() feedHistory {
	history := feedHistory{Attempts: make(map[string]feedAttempt)}
	for _, dir := range []string{p.root, p.work} {
		if dir == "" {
			continue
		}
		data, e := privateFile(filepath.Join(dir, "feed-checks.json"), 8192)
		var saved feedHistory
		if e != nil || routing.DecodeObject(data, &saved) != nil {
			continue
		}
		for key, a := range saved.Attempts {
			if a.At > history.Attempts[key].At {
				history.Attempts[key] = a
			}
		}
	}
	return history
}

func (p *PersistentBackend) recordFeedAttempt(f subscription, a feedAttempt) {
	// Keep the file bounded to the configured subscriptions.
	previous := p.feedHistory()
	next := feedHistory{Attempts: make(map[string]feedAttempt)}
	for _, other := range p.feeds {
		if other.ID == f.ID {
			continue
		}
		key := other.checkKey()
		if saved, ok := previous.Attempts[key]; ok {
			next.Attempts[key] = saved
		}
	}
	next.Attempts[f.checkKey()] = a
	// If persistent storage is full, still avoid a request every minute.
	for _, dir := range []string{p.root, p.work} {
		if dir != "" && privateDir(dir) == nil && atomicPrivate(filepath.Join(dir, "feed-checks.json"), pretty(next)) == nil {
			return
		}
	}
}

func (f subscription) nextCheck(now time.Time, a feedAttempt) int64 {
	if !f.valid() || f.Hours == 0 {
		return 0
	}
	last := f.Updated
	if a.At <= now.Unix() {
		last = max(last, a.At)
	}
	return last + int64(f.Hours)*3600
}

func (f subscription) due(now time.Time, a feedAttempt) bool {
	next := f.nextCheck(now, a)
	return next > 0 && now.Unix() >= next
}

func (p *PersistentBackend) feedStatus() []map[string]any {
	out := []map[string]any{}
	if len(p.feeds) == 0 {
		return out
	}
	history := p.feedHistory()
	for _, f := range p.feeds {
		attempt := history.Attempts[f.checkKey()]
		var ids []string
		for _, part := range f.parts() {
			ids = append(ids, f.ID+part.suffix)
		}
		out = append(out, map[string]any{"id": f.ID, "source": f.Source, "via": f.Via, "hours": f.Hours, "phase": f.Phase, "updated": f.Updated, "parts": ids, "attempt": attempt, "next_check": f.nextCheck(time.Now(), attempt)})
	}
	return out
}

func (p *PersistentBackend) watchFeeds(ctx context.Context, store *state.Store) {
	ticker := time.NewTicker(time.Minute)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case now := <-ticker.C:
			p.checkFeeds(ctx, store, now)
		}
	}
}

// Rollback deliberately keeps the rejected desired generation for diagnostics.
// Only the scheduler's own candidate may be superseded without manual review.
// Stage checks the original sequence again after the download.
type feedCandidate struct {
	Base     string `json:"base"`
	Target   string `json:"target"`
	Revision uint64 `json:"revision"`
}

func (p *PersistentBackend) feedCanStage(r state.Record) bool {
	if r.Active == "" || r.Pending != nil || !r.Enabled || r.Protection != "active" {
		return false
	}
	if r.Active == r.Desired {
		return true
	}
	var recorded feedCandidate
	data, err := privateFile(filepath.Join(p.root, "feed-candidate.json"), 1024)
	return err == nil && routing.DecodeObject(data, &recorded) == nil &&
		recorded == (feedCandidate{r.Active, r.Desired, r.Revision})
}

func (p *PersistentBackend) checkFeeds(ctx context.Context, store *state.Store, now time.Time) {
	snap, err := store.Status()
	r := snap.Record
	if err != nil || !p.feedCanStage(r) || !editable(r, p.binding) || r.Installation != p.binding.Installation {
		return
	}
	scoped, err := p.forGeneration(r.Active)
	if err != nil {
		return
	}
	if len(scoped.feeds) == 0 {
		return
	}
	history := scoped.feedHistory()
	for _, f := range scoped.feeds {
		if !f.due(now, history.Attempts[f.checkKey()]) {
			continue
		}
		// Separate backend and store from the guard loop. Stage rechecks the
		// original sequence under the writer lock after network I/O completes.
		s, b, e := OpenPersistent(PersistentRoot)
		if e != nil || b.binding.Installation != r.Installation {
			return
		}
		plan, _, _, e := s.PanelPlan(r, false)
		if e != nil {
			return
		}
		result := b.refreshFeed(ctx, s, state.NewCoordinator(s, b), r, f, now, feedClient(plan.Model.Settings.DNS.Bootstrap))
		if ctx.Err() != nil {
			return
		}
		if result == "updated" {
			f.Updated = now.Unix()
		}
		scoped.recordFeedAttempt(f, feedAttempt{now.Unix(), result})
		// At most one download per tick. A changed generation invalidates all
		// remaining work, and failures never monopolize the next minute.
		return
	}
}
func (p *PersistentBackend) refreshFeed(ctx context.Context, s *state.Store, coordinator *state.Coordinator, r state.Record, f subscription, now time.Time, fetch feedFetch) string {
	rows, err := downloadFeed(ctx, f, now, fetch)
	if err != nil {
		return "failed"
	}
	ed, err := openEditor(s, p, r)
	if err != nil {
		return "failed"
	}
	review := ed.needsFeedReview(f, rows)
	f.Updated = now.Unix()
	d, err := ed.changeFeed("refresh", f, rows)
	if err != nil {
		return "failed"
	}
	if d.Added+d.Removed == 0 {
		return "unchanged"
	}
	// A removal could make a previously protected destination go direct.
	// Broad expansions need review, including changes to the Voice pool.
	if review || d.Removed > 0 || d.Added > 100 {
		return "review"
	}
	next, err := ed.build(PanelChange{Sequence: r.Sequence, Feed: &feedAction{Op: "refresh", ID: f.ID}})
	if err != nil || ctx.Err() != nil {
		return "failed"
	}
	entries, err := os.ReadDir(filepath.Join(p.root, "generations"))
	var space syscall.Statfs_t
	if err != nil || len(entries) >= 128 || syscall.Statfs(p.root, &space) != nil || uint64(space.Bavail)*uint64(space.Bsize) < 96<<20 {
		return "review"
	}
	gen, err := next.stage(s, filepath.Join(p.root, "objects", PatchedEngineSHA256, "mihomo"), r.Revision)
	if err != nil {
		return "failed"
	}
	// Record ownership before activation so a supervisor restart during
	// rollback cannot turn this update into a permanent manual draft.
	if atomicPrivate(filepath.Join(p.root, "feed-candidate.json"), pretty(feedCandidate{r.Active, gen.ID, gen.Revision})) != nil {
		return "failed"
	}
	if coordinator.ApplyReviewed(r.Revision+1, r.Sequence+1, gen.ID) != nil {
		return "failed"
	}
	return "updated"
}

// A single new prefix, suffix or pattern can affect many destinations.
// Ask for review for broad networks, top-level suffixes and new expressions.
func (ed *editor) needsFeedReview(f subscription, rows feedRows) bool {
	for _, part := range f.parts() {
		id := f.ID + part.suffix
		seen := map[string]bool{}
		for _, s := range ed.contents[id] {
			seen[s] = true
		}
		for _, v := range rows[id] {
			if seen[v] {
				continue
			}
			switch part.kind {
			case "domain-regex":
				return true
			case "ipv4-cidr":
				p, err := netip.ParsePrefix(v)
				if err != nil || p.Bits() < 24 || !publicFeedIP(p.Addr()) {
					return true
				}
			case "domain-suffix":
				if !strings.Contains(v, ".") {
					return true
				}
			}
		}
	}
	return false
}
