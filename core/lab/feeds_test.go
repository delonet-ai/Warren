package lab

import (
	"context"
	"encoding/json"
	"errors"
	"net/netip"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
	"warren/core/routing"
)

func feedEditor(t *testing.T) *editor {
	t.Helper()
	s := wizardFixture(t)
	creds, e := routing.ReopenSplit(s.prepared, s.files["mihomo.yaml"], s.binding.LANIP, s.binding.PriorityGroup)
	if e != nil {
		t.Fatal(e)
	}
	ed := &editor{model: s.plan.Model, binding: s.binding, creds: creds, contents: map[string][]string{}}
	for _, l := range ed.model.Lists {
		ed.contents[l.ID] = s.prepared.Entries(l.ID)
	}
	return ed
}
func TestFeedPolicy(t *testing.T) {
	ed := feedEditor(t)
	a := feedAction{Op: "add", ID: "news", Source: "meta", Phase: "normal", Via: "wan", Hours: 24}
	f, e := ed.feedRequest(a)
	if e != nil {
		t.Fatal(e)
	}
	rows := feedRows{"news": {"news.test"}, "news-ip": {"1.1.1.1/32"}}
	d, e := ed.changeFeed("add", f, rows)
	if e != nil || d.Added != 2 {
		t.Fatal(d, e)
	}
	if _, e = ed.feedRequest(a); e == nil {
		t.Fatal("duplicate feed")
	}
	if _, e = ed.build(PanelChange{Sequence: 2, Lists: []PanelList{{ID: f.ID, Operation: "delete"}}}); e == nil {
		t.Fatal("direct feed edit")
	}
	next, e := ed.build(PanelChange{Sequence: 2, Lists: []PanelList{{ID: "proxy", Operation: "add", Text: "local.test"}}})
	if e != nil {
		t.Fatal(e)
	}
	var x exitPolicy
	if routing.DecodeObject(next.policy, &x) != nil || len(x.Feeds) != 1 || x.Feeds[0] != f {
		t.Fatal("metadata lost")
	}
	before := slices.Clone(ed.contents["proxy"])
	d, e = ed.changeFeed("refresh", f, feedRows{"news": {"new.test"}, "news-ip": rows["news-ip"]})
	if e != nil || d.Added != 1 || d.Removed != 1 || !slices.Equal(before, ed.contents["proxy"]) {
		t.Fatal("refresh", e)
	}
	f.Phase = "priority"
	f.Hours = 0
	if _, e = ed.changeFeed("settings", f, nil); e != nil {
		t.Fatal(e)
	}
	if _, e = ed.build(PanelChange{Sequence: 2, Feed: &a}); e != nil {
		t.Fatal(e)
	}
	for _, r := range ed.model.Rules {
		if f.owns(r.ListRef) && r.GroupRef != "aitools" {
			t.Fatal("wrong phase")
		}
	}
	if _, e = ed.build(PanelChange{Sequence: 2, Lists: []PanelList{{ID: "news-ip", Operation: "move", Phase: "normal"}}}); e != nil {
		t.Fatal(e)
	}
	if _, e = ed.changeFeed("detach", f, nil); e != nil || len(ed.feeds) != 0 || ed.contents["news"][0] != "new.test" {
		t.Fatal(e)
	}
}
func TestFeedPreview(t *testing.T) {
	f := subscription{ID: "telegram", Source: "telegram", Phase: "normal", Via: "general", Hours: 24}
	dir := filepath.Join(t.TempDir(), "private")
	n := 0
	fetch := func(ctx context.Context, src, via string) ([]byte, error) {
		n++
		if via != "general" {
			t.Fatal("fallback")
		}
		if strings.Contains(src, "Subnets") {
			return []byte("1.1.1.0/24"), nil
		}
		return []byte("example.org"), nil
	}
	now := time.Unix(1800000000, 0)
	snap, err := feedPreview(dir, "admin", "", f, now, fetch)
	if err != nil || len(snap.Rows) != 2 || n != 2 {
		t.Fatal(err)
	}
	if _, err = feedPreview(dir, "admin", "confirm", f, now, fetch); err != nil || n != 2 {
		t.Fatal("double fetch", err)
	}
	if _, err = feedPreview(dir, "another", "confirm", f, now, fetch); err == nil {
		t.Fatal("wrong session")
	}
	if _, err = feedPreview(dir, "admin", "confirm", f, now.Add(6*time.Minute), fetch); err == nil {
		t.Fatal("stale")
	}
	if rows, e := downloadFeed(t.Context(), f, now, func(c context.Context, u, v string) ([]byte, error) {
		if strings.Contains(u, "Subnets") {
			return nil, errors.New("offline")
		}
		return fetch(c, u, v)
	}); e == nil || rows != nil {
		t.Fatal("partial feed")
	}
	f.Updated = now.Unix()
	if f.due(now, feedAttempt{}) || !f.due(now.Add(24*time.Hour), feedAttempt{}) || f.due(now.Add(25*time.Hour), feedAttempt{now.Unix() + 25*3600 - 120, "failed"}) {
		t.Fatal("schedule")
	}
	f.Hours = 0
	if f.due(now.Add(25*time.Hour), feedAttempt{}) {
		t.Fatal("pause")
	}
}
func TestFeedInputs(t *testing.T) {
	for _, bad := range []string{"http://example.org/a", "https://a:123/list", "https://a/x?k=secret", "https://a@b/list", "file:///tmp/a", "https://a/list#token"} {
		if _, e := feedURL(bad); e == nil {
			t.Error("invalid address")
		}
	}
	for _, bad := range []string{"::1", "0.1.2.3", "192.168.0.1", "100.64.0.1", "169.254.169.254", "127.0.0.1", "198.18.0.1", "242.0.0.1", "224.0.0.1"} {
		if publicFeedIP(netip.MustParseAddr(bad)) {
			t.Error("local target")
		}
	}
	now := time.Unix(1800000000, 0)
	f := subscription{ID: "list", Phase: "normal", URL: "https://example.org/private-name", Source: "domain-suffix", Via: "wan"}
	for _, bad := range []string{"", "# blank", "<html>", "a.test\na.test", "\xff", "example.org/path"} {
		if _, e := downloadFeed(t.Context(), f, now, func(context.Context, string, string) ([]byte, error) { return []byte(bad), nil }); e == nil {
			t.Error("accepted invalid list")
		}
	}
	status, _ := json.Marshal((&PersistentBackend{feeds: []subscription{f}, work: t.TempDir()}).feedStatus())
	if strings.Contains(string(status), "private-name") {
		t.Fatal("exposed source")
	}
	f.URL = ""
	f.Source = "voice"
	b := []byte(`{"creationTime":"2027-01-15T00:00:00Z","prefixes":[{"ipv4Prefix":"8.8.8.8/32"}]}`)
	if _, e := decodeFeed(f, b, now); e != nil {
		t.Fatal(e)
	}
	if _, e := decodeFeed(f, b, now.Add(100*24*time.Hour)); e == nil {
		t.Fatal("stale voice")
	}
	if _, e := decodeFeed(f, []byte(strings.Replace(string(b), "/32", "/24", 1)), now); e == nil {
		t.Fatal("widened voice")
	}
	f.Source = "ai-global"
	if _, e := decodeFeed(f, []byte(`{"version":2,"rules":[{"domain":["a.test"],"domain_suffix":["b.test"],"domain_regex":"example"}]}`), now); e != nil {
		t.Fatal(e)
	}
}

// Optional comparison against an already downloaded, public corpus.
func TestFeedOfflineCorpus(t *testing.T) {
	dir := os.Getenv("WARREN_FEED_FIXTURES")
	if dir == "" {
		t.Skip("no public corpus")
	}
	ed := feedEditor(t)
	for _, id := range []string{"inside", "meta", "telegram", "cloudflare", "google-ai", "voice", "ai-global", "ai-ru", "ai-cn"} {
		f := subscription{Source: id, ID: id, Phase: "normal", Via: "wan"}
		rows, e := downloadFeed(t.Context(), f, time.Date(2026, 12, 21, 0, 0, 0, 0, time.UTC), func(ctx context.Context, u, via string) ([]byte, error) {
			name := filepath.Base(u)
			if name == "chatgpt-voice.json" {
				name = "voice.json"
			}
			if strings.Contains(u, "Subnets") && id != "cloudflare" || strings.Contains(u, "Services") && id == "cloudflare" {
				name = id + "-extra.lst"
			}
			return os.ReadFile(filepath.Join(dir, name))
		})
		if e != nil {
			t.Fatal(id, e)
		}
		d, e := ed.changeFeed("add", f, rows)
		if e != nil {
			t.Fatal(id, e)
		}
		t.Log(id, d.Added)
	}
	if _, e := ed.build(PanelChange{Sequence: 2, Feed: &feedAction{}}); e != nil {
		t.Fatal(e)
	}
}

func TestWeeklyFeedChecksSurviveRestart(t *testing.T) {
	const week = 7 * 24 * time.Hour
	start := time.Unix(1700000000, 0)
	f := subscription{ID: "telegram", Source: "telegram", Via: "wan", Phase: "normal", Hours: 168, Updated: start.Unix()}
	other := subscription{ID: "inside", Source: "inside", Via: "general", Phase: "normal", Hours: 168, Updated: start.Unix()}
	if f.due(start.Add(week-time.Second), feedAttempt{}) || !f.due(start.Add(week), feedAttempt{}) {
		t.Fatal("first interval")
	}
	for _, result := range []string{"failed", "unchanged", "review", "updated"} {
		t.Run(result, func(t *testing.T) {
			root := filepath.Join(t.TempDir(), "store")
			if err := os.Mkdir(root, 0700); err != nil {
				t.Fatal(err)
			}
			current := f
			checked := start.Add(week)
			p := &PersistentBackend{root: root, work: t.TempDir(), feeds: []subscription{current, other}}
			if result == "updated" {
				current.Updated = checked.Unix()
			}
			p.recordFeedAttempt(current, feedAttempt{checked.Unix(), result})
			p.feeds[0] = current
			p.recordFeedAttempt(other, feedAttempt{checked.Add(time.Minute).Unix(), "unchanged"})
			restarted := &PersistentBackend{root: root, work: t.TempDir(), feeds: []subscription{current, other}}
			a := restarted.feedHistory().Attempts[current.checkKey()]
			if a.Result != result || current.due(checked.Add(30*time.Minute), a) || current.due(checked.Add(week-time.Second), a) || !current.due(checked.Add(week), a) {
				t.Fatal("lost check time", a)
			}
			if restarted.feedStatus()[0]["next_check"] != checked.Add(week).Unix() {
				t.Fatal("wrong next check")
			}
			current.Hours = 0
			if current.due(checked.Add(2*week), a) {
				t.Fatal("manual feed scheduled")
			}
			current.Hours = 24
			if current.checkKey() != p.feeds[0].checkKey() || !current.due(checked.Add(24*time.Hour), a) {
				t.Fatal("explicit interval")
			}
		})
	}
}
