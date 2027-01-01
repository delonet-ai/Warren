package lab

import (
	"context"
	"crypto/tls"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"warren/core/routing"
)

// Source settings live in the private, generation-bound policy. The URL is
// never sent back by the overview, even to the browser that registered it.
type subscription struct {
	ID      string `json:"id"`
	Source  string `json:"source"`
	URL     string `json:"url,omitempty"`
	Via     string `json:"via"`
	Hours   int    `json:"hours"`
	Phase   string `json:"phase"`
	Updated int64  `json:"updated"`
}
type feedPart struct{ suffix, kind, path string }
type feedRows map[string][]string
type feedFetch func(context.Context, string, string) ([]byte, error)

const feedLimit = 1 << 20
const itdogBase = "https://raw.githubusercontent.com/itdoginfo/allow-domains/main/"
const aiBase = "https://raw.githubusercontent.com/MetaCubeX/meta-rules-dat/sing/geo/geosite/category-ai-"

var errFeedTransport = panelError("Не удалось получить подписку. Проверьте HTTPS, DNS и канал загрузки")

func (f subscription) parts() []feedPart {
	switch f.Source {
	case "inside":
		return []feedPart{{"", "domain-suffix", itdogBase + "Russia/inside-raw.lst"}}
	case "google-ai":
		return []feedPart{{"", "domain-suffix", itdogBase + "Services/google_ai.lst"}}
	case "meta", "telegram", "cloudflare":
		return []feedPart{{"", "domain-suffix", itdogBase + "Services/" + f.Source + ".lst"}, {"-ip", "ipv4-cidr", itdogBase + "Subnets/IPv4/" + f.Source + ".lst"}}
	case "ai-global", "ai-cn", "ai-ru":
		region := map[string]string{"ai-global": "!cn", "ai-cn": "cn", "ai-ru": "ru"}[f.Source]
		path := aiBase + region + ".json"
		parts := []feedPart{{"", "domain-suffix", path}}
		if region != "ru" {
			parts = append(parts, feedPart{"-exact", "domain-exact", path})
		}
		if region == "!cn" {
			parts = append(parts, feedPart{"-regex", "domain-regex", path})
		}
		return parts
	case "voice":
		return []feedPart{{"", "ipv4-cidr", "https://openai.com/chatgpt-voice.json"}}
	case "domain-suffix", "domain-exact", "ipv4-cidr":
		if _, e := feedURL(f.URL); e == nil {
			return []feedPart{{"", f.Source, f.URL}}
		}
	}
	return nil
}
func (f subscription) valid() bool {
	parts := f.parts()
	return routingID.MatchString(f.ID) && len(f.ID) <= 52 && len(parts) > 0 && (f.URL == "" || f.URL == parts[0].path) &&
		(f.Via == "wan" || f.Via == "general") && (f.Phase == "normal" || f.Phase == "priority") && slices.Contains([]int{0, 6, 12, 24, 168}, f.Hours)
}

func feedURL(raw string) (*url.URL, error) {
	u, e := url.Parse(raw)
	if e != nil || len(raw) > 512 || u.Scheme != "https" || u.Hostname() == "" || u.Host != u.Hostname() || u.User != nil || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" || u.Path == "" || strings.ContainsAny(raw, "\\#\r\n") {
		return nil, panelError("Укажите публичный HTTPS-файл без реквизитов, порта и параметров")
	}
	return u, nil
}

func publicFeedIP(ip netip.Addr) bool {
	if !ip.Is4() || !ip.IsGlobalUnicast() || ip.IsPrivate() || ip.As4()[0] == 0 || ip.As4()[0] >= 224 {
		return false
	}
	for _, prefix := range []string{"100.64.0.0/10", "192.0.0.0/24", "192.0.2.0/24", "192.88.99.0/24", "198.18.0.0/15", "198.51.100.0/24", "203.0.113.0/24"} {
		if netip.MustParsePrefix(prefix).Contains(ip) {
			return false
		}
	}
	return true
}

// The router's own resolver can return FakeIP. Use the profile's bootstrap
// DNS rather than depending on a list being updated to resolve its source.
func feedClient(bootstrap []string) feedFetch {
	return func(ctx context.Context, raw, via string) ([]byte, error) {
		if len(bootstrap) == 0 {
			return nil, panelError("Не настроен начальный DNS")
		}
		dns, e := netip.ParseAddr(bootstrap[0])
		if e != nil || !dns.Is4() || !dns.IsGlobalUnicast() {
			return nil, panelError("Проверьте начальный DNS")
		}
		resolver := &net.Resolver{PreferGo: true, Dial: func(ctx context.Context, network, _ string) (net.Conn, error) {
			return (&net.Dialer{Timeout: 3 * time.Second}).DialContext(ctx, network, netip.AddrPortFrom(dns, 53).String())
		}}
		return fetchFeed(ctx, resolver, raw, via)
	}
}

// Resolve once and pin both direct and CONNECT destinations. Keep the
// original name for TLS and HTTP, never follow redirects or use env proxies.
func fetchFeed(ctx context.Context, resolver *net.Resolver, raw, via string) ([]byte, error) {
	u, e := feedURL(raw)
	if e != nil {
		return nil, e
	}
	bad := panelError("Не удалось получить подписку. Проверьте HTTPS, DNS и канал загрузки")
	host := u.Hostname()
	ips, e := resolver.LookupNetIP(ctx, "ip4", host)
	if e != nil {
		return nil, errFeedTransport
	}
	if len(ips) == 0 {
		return nil, bad
	}
	local, e := net.InterfaceAddrs()
	if e != nil {
		return nil, bad
	}
	for _, ip := range ips {
		if !publicFeedIP(ip.Unmap()) {
			return nil, bad
		}
		for _, a := range local {
			if p, err := netip.ParsePrefix(a.String()); err == nil && p.Addr().Unmap() == ip.Unmap() {
				return nil, bad
			}
		}
	}
	u.Host = ips[0].Unmap().String()
	req, e := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if e != nil {
		return nil, bad
	}
	req.Host = host
	tr := &http.Transport{DisableKeepAlives: true, MaxResponseHeaderBytes: 32768, TLSClientConfig: &tls.Config{ServerName: host, MinVersion: tls.VersionTLS12}}
	if via == "general" {
		tr.Proxy = http.ProxyURL(&url.URL{Scheme: "http", Host: "127.0.0.1:1537"})
	} else if via != "wan" {
		return nil, bad
	}
	resp, e := tr.RoundTrip(req)
	if e != nil {
		if _, ok := e.(net.Error); ok || e == io.EOF || e == io.ErrUnexpectedEOF {
			return nil, errFeedTransport
		}
		return nil, bad
	}
	defer resp.Body.Close()
	if resp.StatusCode == 502 || resp.StatusCode == 503 || resp.StatusCode == 504 {
		return nil, errFeedTransport
	}
	if resp.StatusCode != 200 || resp.ContentLength > feedLimit || strings.Contains(strings.ToLower(resp.Header.Get("Content-Type")), "html") {
		return nil, bad
	}
	b, e := io.ReadAll(io.LimitReader(resp.Body, feedLimit+1))
	if e != nil {
		return nil, errFeedTransport
	}
	if len(b) == 0 || len(b) > feedLimit {
		return nil, bad
	}
	return b, nil
}

func decodeFeed(f subscription, b []byte, now time.Time) (map[string][]string, error) {
	bad := panelError("Неверный формат, дата или состав подписки")
	if len(b) == 0 || len(b) > feedLimit || !utf8.Valid(b) {
		return nil, bad
	}
	out := map[string][]string{}
	switch f.Source {
	case "voice":
		var v struct {
			Created  string `json:"creationTime"`
			Prefixes []struct {
				IP string `json:"ipv4Prefix"`
			} `json:"prefixes"`
		}
		if routing.DecodeObject(b, &v) != nil {
			return nil, bad
		}
		created, err := time.Parse(time.RFC3339, v.Created)
		if err != nil || created.After(now) || now.Sub(created) > 90*24*time.Hour {
			return nil, bad
		}
		for _, r := range v.Prefixes {
			ip, e := netip.ParsePrefix(r.IP)
			if e != nil || !publicFeedIP(ip.Addr()) || ip.Bits() != 32 {
				return nil, bad
			}
			out["ipv4-cidr"] = append(out["ipv4-cidr"], r.IP)
		}
	case "ai-cn", "ai-ru", "ai-global":
		var v struct {
			Version int `json:"version"`
			Rules   []struct {
				Exact  []string `json:"domain"`
				Suffix []string `json:"domain_suffix"`
				Regex  string   `json:"domain_regex"`
			} `json:"rules"`
		}
		if routing.DecodeObject(b, &v) != nil || v.Version != 2 || len(v.Rules) != 1 {
			return nil, bad
		}
		r := v.Rules[0]
		out["domain-suffix"] = r.Suffix
		if r.Exact != nil {
			out["domain-exact"] = r.Exact
		}
		if r.Regex != "" {
			out["domain-regex"] = []string{r.Regex}
		}
		if len(out) != len(f.parts()) {
			return nil, bad
		}
	default:
		return nil, bad
	}
	return out, nil
}

func downloadFeed(ctx context.Context, f subscription, now time.Time, fetch feedFetch) (feedRows, error) {
	if !f.valid() {
		return nil, panelError("Проверьте источник, расписание и назначение подписки")
	}
	ctx, cancel := context.WithTimeout(ctx, 12*time.Second)
	defer cancel()
	rows := feedRows{}
	cache := map[string]map[string][]string{}
	for _, part := range f.parts() {
		data := cache[part.path]
		if data == nil {
			b, e := fetch(ctx, part.path, f.Via)
			if e != nil {
				return nil, e
			}
			if f.Source == "voice" || strings.HasPrefix(f.Source, "ai-") {
				data, e = decodeFeed(f, b, now)
				if e != nil {
					return nil, e
				}
			} else {
				if len(b) > feedLimit || !utf8.Valid(b) {
					return nil, panelError("Проверьте размер и кодировку списка")
				}
				data = map[string][]string{}
				for line := range strings.SplitSeq(string(b), "\n") {
					line = strings.TrimSpace(line)
					if line == "" || strings.HasPrefix(line, "#") {
						continue
					}
					if f.Source == "inside" && line == ".ua" {
						line = "ua"
					}
					data[part.kind] = append(data[part.kind], line)
				}
			}
			cache[part.path] = data
		}
		values := data[part.kind]
		if len(values) == 0 || len(values) > 50000 {
			return nil, panelError("Пустой или слишком большой список")
		}
		raw, e := (listChange{Add: values}).data("", part.kind, nil)
		if e != nil {
			return nil, panelError("Неверные или повторяющиеся записи подписки")
		}
		rows[f.ID+part.suffix] = strings.Split(strings.TrimSuffix(string(raw), "\n"), "\n")
	}
	return rows, nil
}
