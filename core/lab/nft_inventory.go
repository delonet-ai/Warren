package lab

import (
	"encoding/binary"
	"encoding/json"
	"net/netip"
	"reflect"
	"slices"
	"sort"
	"strconv"
)

// nft auto-merge can turn adjacent source prefixes into one range.
type ipSpan struct{ first, last uint64 }

func ipNumber(a netip.Addr) uint64 { b := a.As4(); return uint64(binary.BigEndian.Uint32(b[:])) }
func sourceSpans(items []any) []ipSpan {
	var spans []ipSpan
	for _, item := range items {
		var a, b string
		switch v := item.(type) {
		case string:
			a = v
		case map[string]any:
			if len(v) != 1 {
				return nil
			}
			if pair, ok := v["range"].([]any); ok && len(pair) == 2 {
				a, _ = pair[0].(string)
				b, _ = pair[1].(string)
				if b == "" {
					return nil
				}
			} else if raw, ok := v["prefix"].(map[string]any); ok {
				addr, _ := raw["addr"].(string)
				ip, e := netip.ParseAddr(addr)
				bits, ok := raw["len"].(float64)
				if e != nil || !ip.Is4() || !ok || bits < 0 || bits > 32 || bits != float64(int(bits)) {
					return nil
				}
				a = netip.PrefixFrom(ip, int(bits)).String()
			}
		}
		if p, e := netip.ParsePrefix(a); e == nil && b == "" && p.Addr().Is4() && p == p.Masked() {
			start := ipNumber(p.Addr())
			spans = append(spans, ipSpan{start, start + (1 << (32 - p.Bits())) - 1})
			continue
		}
		if b == "" {
			b = a
		}
		lo, e := netip.ParseAddr(a)
		hi, f := netip.ParseAddr(b)
		if e != nil || f != nil || !lo.Is4() || !hi.Is4() || hi.Less(lo) {
			return nil
		}
		spans = append(spans, ipSpan{ipNumber(lo), ipNumber(hi)})
	}
	sort.Slice(spans, func(i, j int) bool { return spans[i].first < spans[j].first })
	var merged []ipSpan
	for _, v := range spans {
		if n := len(merged); n > 0 && merged[n-1].last+1 >= v.first {
			merged[n-1].last = max(merged[n-1].last, v.last)
		} else {
			merged = append(merged, v)
		}
	}
	return merged
}

type nftObject = map[string]any
type nftChain struct {
	Type, Hook, Policy string
	Prio               int
	Rules              [][]nftObject
}

// Match the effective expressions emitted by nft 1.1.6. Handles, comments
// and live packet/byte counters are not proof of the rule's verdict.
func wantedChains(s Spec) map[string]nftChain {
	meta := func(k string) nftObject { return nftObject{"meta": nftObject{"key": k}} }
	payload := func(p, f string) nftObject { return nftObject{"payload": nftObject{"protocol": p, "field": f}} }
	match := func(left, right any) nftObject {
		return nftObject{"match": nftObject{"op": "==", "left": left, "right": right}}
	}
	iif := match(meta("iifname"), "@ingress")
	src := match(payload("ip", "saddr"), "@sources")
	p, _ := netip.ParsePrefix(s.LANPrefix)
	dst := match(payload("ip", "daddr"), nftObject{"prefix": nftObject{"addr": p.Addr().String(), "len": float64(p.Bits())}})
	proto := match(meta("l4proto"), nftObject{"set": []any{"tcp", "udp"}})
	port := match(payload("th", "dport"), float64(53))
	ret, drop, count := nftObject{"return": nil}, nftObject{"drop": nil}, nftObject{"counter": nil}
	local := match(nftObject{"fib": nftObject{"result": "type", "flags": []any{"daddr"}}}, "local")
	markValue, _ := strconv.ParseUint(Mark, 0, 32)
	mark := nftObject{"mangle": nftObject{"key": meta("mark"), "value": nftObject{"|": []any{meta("mark"), float64(markValue)}}}}
	return map[string]nftChain{
		"guard": {"filter", "forward", "accept", -10, [][]nftObject{
			{iif, src, dst, ret}, {iif, src, count, drop}, {iif, match(meta("nfproto"), "ipv6"), count, drop}}},
		"capture": {"filter", "prerouting", "accept", -150, [][]nftObject{
			{iif, src, local, ret}, {iif, src, dst, ret}, {iif, src, proto, port, ret},
			{iif, src, proto, count, mark, {"tproxy": nftObject{"family": "ip", "addr": "127.0.0.1", "port": float64(1536)}}, {"accept": nil}}}},
		"dns": {"nat", "prerouting", "accept", -100, [][]nftObject{
			{iif, src, proto, port, count, {"dnat": nftObject{"family": "ip", "addr": s.LANIP, "port": float64(1053)}}}}},
	}
}

func (c *Controller) inspectRules() (guard, capture bool, err error) {
	b, e := c.run([]string{"nft", "-j", "list", "table", "inet", Table}, nil)
	if e != nil {
		return false, false, e
	}
	return inspectRules(b, c.spec)
}

func inspectRules(data []byte, s Spec) (bool, bool, error) {
	return inspectTable(data, s, false)
}

// A partially damaged capture or an extra chain is not a boot guard.
func (c *Controller) bootGuardOnly() bool {
	b, err := c.run([]string{"nft", "-j", "list", "table", "inet", Table}, nil)
	if err != nil {
		return false
	}
	ok, _, err := inspectTable(b, c.spec, true)
	return err == nil && ok
}

func inspectTable(data []byte, s Spec, guardOnly bool) (bool, bool, error) {
	var doc struct{ NFTables []map[string]json.RawMessage }
	if json.Unmarshal(data, &doc) != nil {
		return false, false, failure(4, "неверный nft inventory")
	}
	chains := map[string]nftChain{}
	var ingress, sources, owner bool
	for _, entry := range doc.NFTables {
		for kind, raw := range entry {
			var obj struct {
				Family, Table, Name, Comment, Type, Chain, Hook, Policy string
				Prio                                                    int
				Elem                                                    []any
				Expr                                                    []nftObject
			}
			if json.Unmarshal(raw, &obj) != nil {
				return false, false, failure(4, "неверный объект nft")
			}
			if kind == "table" {
				owner = obj.Name == Table && obj.Family == "inet" && obj.Comment == tag(s)
				continue
			}
			if obj.Table != Table || obj.Family != "inet" {
				continue
			}
			switch kind {
			case "set":
				if obj.Name == "ingress" && obj.Type == "ifname" {
					var got []string
					for _, v := range obj.Elem {
						str, _ := v.(string)
						got = append(got, str)
					}
					want := slices.Clone(s.Interfaces)
					slices.Sort(got)
					slices.Sort(want)
					ingress = slices.Equal(got, slices.Compact(want))
				}
				if obj.Name == "sources" && obj.Type == "ipv4_addr" {
					var want []any
					for _, v := range s.Sources {
						want = append(want, v)
					}
					got := sourceSpans(obj.Elem)
					sources = len(got) > 0 && slices.Equal(got, sourceSpans(want))
				}
			case "chain":
				chains[obj.Name] = nftChain{obj.Type, obj.Hook, obj.Policy, obj.Prio, nil}
			case "rule":
				ch := chains[obj.Chain]
				for _, expr := range obj.Expr {
					if _, ok := expr["counter"]; ok {
						expr["counter"] = nil
					}
				}
				ch.Rules = append(ch.Rules, obj.Expr)
				chains[obj.Chain] = ch
			}
		}
	}
	want := wantedChains(s)
	guard := owner && ingress && sources && reflect.DeepEqual(chains["guard"], want["guard"])
	if guardOnly {
		return guard && len(chains) == 1, false, nil
	}
	return guard, guard && reflect.DeepEqual(chains["capture"], want["capture"]) && reflect.DeepEqual(chains["dns"], want["dns"]), nil
}
