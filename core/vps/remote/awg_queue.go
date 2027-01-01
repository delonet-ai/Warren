package remote

import (
	"encoding/json"
	"fmt"
	"maps"
	"net/netip"
	"os"
	"slices"
	"strconv"
	"strings"
)

// Only a managed awg0 participates. Keep the switch separate from server.json:
// a previous core must still be able to load all clients after a package rollback.
const (
	queueFlag  = awgHome + "/queues-v1"
	queueOwner = "/var/run/warren-awg-qos"
	queueIFB   = "wrn-awg-ifb"
	tcFull     = "/usr/libexec/tc-full"
)

func queuesEnabled() bool { return private(queueFlag, false) }
func queueTools() bool {
	if !executable(tcFull) {
		return false
	}
	for _, m := range []string{"ifb", "sch_htb", "cls_u32", "act_mirred", "sch_ingress"} {
		if !existsAWG("/sys/module/" + m) {
			return false
		}
	}
	return true
}
func installQueueTools() error {
	if queueTools() {
		return nil
	}
	const apk = "/usr/bin/apk"
	args := []string{"--cache-max-age", "1440", "add", "tc-full", "kmod-sched-core", "kmod-ifb"}
	if _, e := localCommand(120, nil, apk, args...); e != nil {
		return errService
	}
	if !queueTools() {
		return errService
	}
	return nil
}

// Class minors and filter preferences are derived from validated host addresses,
// never from names or options supplied by a caller. Rates in tc JSON are B/s.
type queueRates map[int]int

func wantedRates(peers []peer) queueRates {
	r := queueRates{}
	for _, p := range peers {
		if n := qosBytes(p.Profile); n != 0 {
			a := netip.MustParsePrefix(p.Address).Addr().As4()
			r[int(a[3])] = n
		}
	}
	return r
}

type tcEntry struct {
	Kind, Handle, Parent, Protocol, Class string
	Pref, Rate, Ceil                      int
	Root                                  bool
	Options                               struct {
		Limit, Target, Interval int
		FlowID                  string
		Match                   *struct {
			Value, Mask string
			Off         int
		}
		Actions []struct {
			Kind, Direction string
			Redirect        string `json:"mirred_action"`
			Device          string `json:"to_dev"`
		}
	}
}
type queueLink struct {
	dev, major, dir string
	off             int
}

var queueLinks = []queueLink{{queueIFB, "341", "src", 12}, {"awg0", "342", "dst", 16}}

func (l queueLink) id(n int) string { return fmt.Sprintf("%s:%x", l.major, n) }
func leafID(n int) string           { return fmt.Sprintf("%x:", 0x3500+n) }
func queueTarget(rate int) int {
	if rate == 125000 {
		return 12
	}
	return 5
}

func tcList(kind, dev string, extra ...string) ([]tcEntry, error) {
	raw, e := localCommand(3, nil, tcFull, append([]string{"-j", kind, "show", "dev", dev}, extra...)...)
	var out []tcEntry
	if e != nil || json.Unmarshal([]byte(raw), &out) != nil || out == nil {
		return nil, errService
	}
	return out, nil
}
func tcApply(lines string) error {
	if lines == "" {
		return nil
	}
	_, e := localCommand(8, []byte(lines), tcFull, "-batch", "-")
	return e
}

type queueView struct {
	root, ingress             bool
	classes                   queueRates
	leaves, filters, redirect map[int]bool
}

func newQueueView() queueView {
	return queueView{classes: queueRates{}, leaves: map[int]bool{}, filters: map[int]bool{}, redirect: map[int]bool{}}
}
func (v queueView) complete(l queueLink, r queueRates) bool {
	if !v.root || !maps.Equal(v.classes, r) || len(v.leaves) != len(r) || len(v.filters) != len(r) {
		return false
	}
	if l.dev == "awg0" && (!v.ingress || len(v.redirect) != len(r)) {
		return false
	}
	for n := range r {
		if !v.leaves[n] || !v.filters[n] || l.dev == "awg0" && !v.redirect[n] {
			return false
		}
	}
	return true
}
func minor(l queueLink, id string) int {
	n, e := strconv.ParseUint(strings.TrimPrefix(id, l.major+":"), 16, 8)
	if e != nil || n < 2 || n > 254 || id != l.id(int(n)) {
		return 0
	}
	return int(n)
}
func (v queueView) parseFilters(l queueLink, items []tcEntry, ingress bool) error {
	for _, x := range items {
		n, o := x.Pref, x.Options
		if n < 2 || n > 254 || x.Protocol != "ip" || x.Kind != "u32" {
			return errConflict
		}
		// tc also emits a protocol header and the u32 hash table.
		if o.Match == nil && o.FlowID == "" && len(o.Actions) == 0 {
			continue
		}
		if o.Match == nil || o.Match.Mask != "ffffffff" || o.Match.Value != fmt.Sprintf("ac1b56%02x", n) {
			return errConflict
		}
		if ingress {
			if o.Match.Off != 12 || len(o.Actions) != 1 || o.Actions[0].Kind != "mirred" || o.Actions[0].Redirect != "redirect" || o.Actions[0].Direction != "egress" {
				return errConflict
			}
			if _, dup := v.redirect[n]; dup {
				return errConflict
			}
			v.redirect[n] = o.Actions[0].Device == queueIFB
		} else {
			if o.Match.Off != l.off || o.FlowID != l.id(n) || len(o.Actions) != 0 || v.filters[n] {
				return errConflict
			}
			v.filters[n] = true
		}
	}
	return nil
}
func inspectLink(l queueLink) (queueView, error) {
	return inspectTC(l, tcList)
}

func inspectTC(l queueLink, list func(string, string, ...string) ([]tcEntry, error)) (queueView, error) {
	v := newQueueView()
	qs, e := list("qdisc", l.dev)
	if e != nil {
		return v, e
	}
	for _, x := range qs {
		switch {
		case x.Root && x.Kind == "htb" && x.Handle == l.major+":":
			v.root = true
		case x.Kind == "ingress" && x.Handle == "ffff:" && l.dev == "awg0":
			v.ingress = true
		case x.Root && x.Handle == "0:" && (l.dev == queueIFB || x.Kind == "noqueue"):
		case x.Handle == "0:" && minor(l, x.Parent) != 0: // default leaf after deletion
		case x.Kind == "fq_codel" && minor(l, x.Parent) != 0 && x.Handle == leafID(minor(l, x.Parent)):
		default:
			return v, errConflict
		}
	}
	if v.root {
		// Without parent, tc includes transient per-flow FQ-CoDel classes
		// as soon as traffic starts, and a busy leaf can overflow the dump.
		cs, e := list("class", l.dev, "parent", l.major+":")
		if e != nil {
			return v, e
		}
		for _, c := range cs {
			n := minor(l, c.Handle)
			if c.Class != "htb" || !c.Root || n == 0 {
				return v, errConflict
			}
			v.classes[n] = c.Rate
			if c.Rate != c.Ceil {
				v.classes[n] = 0
			}
		}
		for _, x := range qs {
			if x.Kind != "fq_codel" || x.Root {
				continue
			}
			n := minor(l, x.Parent)
			o := x.Options
			v.leaves[n] = o.Limit == 128 && (o.Target+1)/1000 == queueTarget(v.classes[n]) && (o.Interval+1)/1000 == 100
		}
		fs, e := list("filter", l.dev, "parent", l.major+":")
		if e != nil {
			return v, e
		}
		if e = v.parseFilters(l, fs, false); e != nil {
			return v, e
		}
	}
	if v.ingress {
		fs, e := list("filter", l.dev, "parent", "ffff:")
		if e != nil {
			return v, e
		}
		if e = v.parseFilters(l, fs, true); e != nil {
			return v, e
		}
	}
	return v, nil
}

// Touch only changed classes. A revoked peer must lose its redirect before
// its class is released. An unchanged peer keeps its backlog and counters.
func (v queueView) plan(l queueLink, want queueRates) string {
	var b strings.Builder
	if !v.root {
		fmt.Fprintf(&b, "qdisc add dev %s root handle %s: htb\n", l.dev, l.major)
	}
	if l.dev == "awg0" && !v.ingress {
		b.WriteString("qdisc add dev awg0 ingress\n")
	}
	for _, n := range slices.Sorted(maps.Keys(v.redirect)) {
		if want[n] == 0 || !v.redirect[n] {
			fmt.Fprintf(&b, "filter del dev awg0 parent ffff: protocol ip pref %d\n", n)
		}
	}
	for _, n := range slices.Sorted(maps.Keys(v.filters)) {
		if want[n] == 0 {
			fmt.Fprintf(&b, "filter del dev %s parent %s: protocol ip pref %d\n", l.dev, l.major, n)
		}
	}
	for _, n := range slices.Sorted(maps.Keys(v.classes)) {
		if want[n] == 0 {
			fmt.Fprintf(&b, "class del dev %s classid %s\n", l.dev, l.id(n))
		}
	}
	for _, n := range slices.Sorted(maps.Keys(want)) {
		rate, id := want[n], l.id(n)
		if v.classes[n] != rate {
			fmt.Fprintf(&b, "class replace dev %s parent %s: classid %s htb rate %dbit ceil %dbit burst 4096 cburst 4096 quantum 1380\n", l.dev, l.major, id, rate*8, rate*8)
		}
		if !v.leaves[n] || v.classes[n] != rate {
			fmt.Fprintf(&b, "qdisc replace dev %s parent %s handle %s fq_codel limit 128 target %dms interval 100ms\n", l.dev, id, leafID(n), queueTarget(rate))
		}
		if !v.filters[n] {
			fmt.Fprintf(&b, "filter add dev %s parent %s: protocol ip pref %d u32 match ip %s %s%d/32 flowid %s\n", l.dev, l.major, n, l.dir, awgNetwork, n, id)
		}
		if l.dev == "awg0" && !v.redirect[n] {
			fmt.Fprintf(&b, "filter add dev awg0 parent ffff: protocol ip pref %d u32 match ip src %s%d/32 action mirred egress redirect dev %s\n", n, awgNetwork, n, queueIFB)
		}
	}
	return b.String()
}

func linkValue(dev, key string) string {
	data, _ := os.ReadFile("/sys/class/net/" + dev + "/" + key)
	return strings.TrimSpace(string(data))
}
func queueOwned() bool {
	data, e := read(queueOwner, 64)
	idx := linkValue("awg0", "ifindex")
	return e == nil && idx != "" && string(data) == idx && linkValue("awg0", "ifalias") == awgTag
}
func ifbOwned() bool {
	return linkValue(queueIFB, "ifalias") == "warren-qos-"+linkValue("awg0", "ifindex")
}
func queuesHealthy(want queueRates) bool {
	if !queueOwned() || !ifbOwned() || linkValue(queueIFB, "mtu") != "1380" {
		return false
	}
	flags, _ := strconv.ParseUint(linkValue(queueIFB, "flags"), 0, 32)
	if flags&1 == 0 {
		return false
	}
	for _, l := range queueLinks {
		v, e := inspectLink(l)
		if e != nil || !v.complete(l, want) {
			return false
		}
	}
	return true
}
func clearQueues() error {
	if !existsAWG(queueOwner) {
		return nil
	}
	if !queueOwned() {
		return errConflict
	}
	v, e := inspectLink(queueLinks[1])
	if e != nil {
		return e
	}
	if v.ingress {
		if e = tcApply("qdisc del dev awg0 ingress\n"); e != nil {
			return e
		}
	}
	if v.root {
		if e = tcApply("qdisc del dev awg0 root handle 342:\n"); e != nil {
			return e
		}
	}
	if existsAWG("/sys/class/net/" + queueIFB) {
		if !ifbOwned() {
			return errConflict
		}
		if e = ipAWG("link", "del", queueIFB); e != nil {
			return e
		}
	}
	return os.Remove(queueOwner)
}

func prepareQueues(want queueRates) error {
	if !queueTools() || linkValue("awg0", "ifalias") != awgTag {
		return errService
	}
	if !queueOwned() {
		if existsAWG(queueOwner) || existsAWG("/sys/class/net/"+queueIFB) {
			return errConflict
		}
		// Never replace another QoS manager, including a foreign ingress hook.
		q, e := tcList("qdisc", "awg0")
		if e != nil || len(q) != 1 || !q[0].Root || q[0].Kind != "noqueue" {
			return errConflict
		}
		idx := linkValue("awg0", "ifindex")
		if idx == "" || (&manager{home: "/var/run"}).store("warren-awg-qos", []byte(idx)) != nil {
			return errStore
		}
	}
	if !existsAWG("/sys/class/net/" + queueIFB) {
		if e := ipAWG("link", "add", queueIFB, "type", "ifb"); e != nil {
			return e
		}
		if e := ipAWG("link", "set", queueIFB, "alias", "warren-qos-"+linkValue("awg0", "ifindex")); e != nil {
			_ = ipAWG("link", "del", queueIFB)
			return e
		}
	}
	if !ifbOwned() {
		return errConflict
	}
	if e := ipAWG("link", "set", queueIFB, "mtu", "1380", "up"); e != nil {
		return e
	}
	for _, l := range queueLinks {
		v, e := inspectLink(l)
		if e != nil {
			return e
		}
		if e = tcApply(v.plan(l, want)); e != nil {
			return e
		}
	}
	if !queuesHealthy(want) {
		return errService
	}
	return nil
}
