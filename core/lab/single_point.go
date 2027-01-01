package lab

import (
	"context"
	"net/netip"
	"sync"
	"time"

	"warren/core/routing"
)

// Initial preset only. After installation the regular catalog, group and
// feed editors own the profile. No second source of truth on disk.
type singlePoint struct {
	Sources []string `json:"sources"`
}

// During first setup there is no last-known-good copy. Retry only the
// failed file, within downloadFeed's original deadline for the whole source.
func initialFeedFetch(fetch feedFetch) feedFetch {
	return func(ctx context.Context, url, via string) ([]byte, error) {
		b, err := fetch(ctx, url, via)
		if err != errFeedTransport || ctx.Err() != nil {
			return b, err
		}
		select {
		case <-ctx.Done():
			return nil, err
		case <-time.After(250 * time.Millisecond):
			return fetch(ctx, url, via)
		}
	}
}

func (ed *editor) prepareSingle(c *PanelChange, dir, session, token string, fetch feedFetch) error {
	if c.Sequence != 0 || c.Single == nil || !ed.binding.wholeLAN() || c.Client != ed.binding.LANPrefix ||
		c.Full == nil || *c.Full || c.Device != nil || c.Selection != nil || c.RuleOrder != nil || c.Routing != nil || c.Feed != nil ||
		len(c.Exits) != 1 || c.Exits[0].Group != "general" || c.Exits[0].Via != "" || c.Exits[0].Remove || c.Exits[0].Link == "" ||
		len(c.Groups) != 1 || c.Groups[0].Group != "general" || c.Groups[0].Mode != "select" || len(c.Groups[0].Allowed) != 1 {
		return panelError("Один выход требует всю LAN, одну ссылку, один конечный IPv4 и режим по спискам")
	}
	dns, err := netip.ParseAddr(c.DNS)
	if err != nil || !dns.Is4() || !dns.IsGlobalUnicast() || dns.String() == ed.binding.LANIP {
		return panelError("Проверьте начальный IPv4 DNS")
	}
	sources := c.Single.Sources
	if len(sources) > 4 {
		return panelError("Выберите до четырёх подписок")
	}
	seen := map[string]bool{}
	for _, id := range sources {
		switch id {
		case "inside", "meta", "telegram", "cloudflare":
		default:
			return panelError("Неизвестная базовая подписка")
		}
		if seen[id] {
			return panelError("Подписка выбрана дважды")
		}
		seen[id] = true
		seen[id+"-ip"] = true
	}
	proxy := false
	for _, x := range c.Lists {
		if x.Operation != "create" || (x.Phase != "normal" && x.Phase != "exclusion" && x.Phase != "block") || (x.Kind != "domain-suffix" && x.Kind != "ipv4-cidr") || seen[x.ID] {
			return panelError("Проверьте имена и назначение личных списков")
		}
		proxy = proxy || x.Phase == "normal"
	}
	if !proxy && len(sources) == 0 {
		return panelError("Выберите подписку или добавьте домены или сети для общего выхода")
	}

	// Before first activation only WAN is available. Pin the preview per
	// source and session, so approval never causes a second network fetch.
	type result struct {
		snap feedSnapshot
		err  error
	}
	results := make([]result, len(sources))
	now := time.Now()
	var wg sync.WaitGroup
	for i, id := range sources {
		wg.Go(func() {
			f := subscription{ID: id, Source: id, Phase: "normal", Via: "wan", Hours: 168}
			snap, e := feedPreview(dir, session+"\x00single/"+id, token, f, now, initialFeedFetch(fetch))
			results[i] = result{snap, e}
		})
	}
	wg.Wait()
	for i, id := range sources {
		if results[i].err != nil {
			return panelError("Подписка " + id + " недоступна или снимок устарел. Повторите проверку или снимите выбор. Профиль не сохранён")
		}
	}
	for i, id := range sources {
		r := results[i]
		f := subscription{ID: id, Source: id, Phase: "normal", Via: "general", Hours: 168, Updated: r.snap.Updated}
		if _, e := ed.changeFeed("add", f, r.snap.Rows); e != nil {
			return e
		}
	}
	// Reuse the managed group selector, even for a pool with one member.
	c.Routing = &routing.GroupChanges{Groups: []routing.GroupChange{{ID: ed.binding.ProbeGroup, Op: "update", Mode: "urltest", Failover: new("priority")}}}
	return nil
}
