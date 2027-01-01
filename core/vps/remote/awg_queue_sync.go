package remote

import (
	"fmt"
	"os"
	"regexp"
	"strconv"
	"strings"
)

// Replace only exact, paired limits in the managed table. A non-dropping
// counter keeps the address, direction and profile available for rollback.
var queueCounter = regexp.MustCompile(`counter packets [0-9]+ bytes [0-9]+`)

func queueSwitch(peers []peer, live map[string]string, enable bool) (string, error) {
	var b strings.Builder
	for _, p := range peers {
		rate := qosBytes(p.Profile)
		if rate == 0 {
			continue
		}
		for _, path := range []struct{ chain, dev, dir string }{{"prerouting", "iifname", "saddr"}, {"postrouting", "oifname", "daddr"}} {
			match := fmt.Sprintf(`%s "awg0" ip %s %s `, path.dev, path.dir, strings.TrimSuffix(p.Address, "/32"))
			tag := fmt.Sprintf(` comment "warren_%s_%s_%s"`, p.Name, p.Profile, path.dir)
			from, to := match+fmt.Sprintf("limit rate over %d bytes/second drop", rate)+tag, match+"counter"+tag
			if !enable {
				from, to = to, from
			}
			seen := false
			for _, line := range strings.Split(live[path.chain], "\n") {
				rule, h, ok := strings.Cut(strings.TrimSpace(line), " # handle ")
				if !ok || !strings.HasSuffix(rule, tag) {
					continue
				}
				id, e := strconv.ParseUint(strings.TrimSpace(h), 10, 64)
				rule = queueCounter.ReplaceAllString(rule, "counter")
				if seen || e != nil || id == 0 || rule != to && rule != from {
					return "", errConflict
				}
				seen = true
				if rule == from {
					fmt.Fprintf(&b, "replace rule inet warren_qos %s handle %d %s\n", path.chain, id, to)
				}
			}
			if !seen {
				return "", errConflict
			}
		}
	}
	return b.String(), nil
}
func queueBatch(peers []peer, enable bool) (string, error) {
	live := map[string]string{}
	for _, chain := range []string{"prerouting", "postrouting"} {
		s, e := localCommand(3, nil, "/usr/sbin/nft", "-a", "list", "chain", "inet", "warren_qos", chain)
		if e != nil {
			return "", e
		}
		live[chain] = s
	}
	return queueSwitch(peers, live, enable)
}
func switchLimits(peers []peer, enable bool) error {
	batch, e := queueBatch(peers, enable)
	if e != nil || batch == "" {
		return e
	}
	_, e = localCommand(4, []byte(batch), "/usr/sbin/nft", "-f", "-")
	return e
}

// The caller holds lockJobs. Before any destructive operation nft must
// already enforce the saved rates. Only retire it after kernel read-back.
func syncQueues(s awgServer, enabled bool) error {
	peers := s.peers()
	want := wantedRates(peers)
	if len(want) == 0 {
		return clearQueues()
	}
	if enabled && queuesHealthy(want) {
		return switchLimits(peers, true)
	}
	if e := switchLimits(peers, false); e != nil {
		return e
	}
	if !enabled {
		return clearQueues()
	}
	if e := prepareQueues(want); e != nil {
		_ = clearQueues()
		return e
	}
	if e := switchLimits(peers, true); e != nil {
		// An nft timeout may have committed the batch. Recheck before cleanup.
		if switchLimits(peers, false) == nil {
			_ = clearQueues()
		}
		return e
	}
	return nil
}
func queueStatus(s awgServer) string {
	if !queuesEnabled() {
		if existsAWG(queueOwner) {
			return "conflict"
		}
		return "off"
	}
	r := wantedRates(s.peers())
	if len(r) == 0 && queueTools() && !existsAWG(queueOwner) {
		return "idle"
	}
	if len(r) > 0 && queuesHealthy(r) {
		if b, e := queueBatch(s.peers(), true); e == nil && b == "" {
			return "active"
		}
	}
	if b, e := queueBatch(s.peers(), false); len(r) > 0 && e == nil && b == "" {
		return "fallback"
	}
	return "conflict"
}
func toggleQueues(s awgServer, on bool) error {
	if !s.matches() || !awgFirewallReady() {
		return errConflict
	}
	if on {
		if e := installQueueTools(); e != nil {
			return e
		}
		if !s.matches() {
			return errStale
		}
		if e := syncQueues(s, true); e != nil {
			return e
		}
		if e := (&manager{home: awgHome}).store("queues-v1", []byte("htb-fq_codel\n")); e != nil {
			_ = os.Remove(queueFlag)
			_ = syncQueues(s, false)
			return e
		}
		return nil
	}
	if e := syncQueues(s, false); e != nil {
		return e
	}
	return os.Remove(queueFlag)
}

// A package downgrade may start a core without queue support. Return to
// nft while the outgoing supervisor can still interpret the queue state.
func ReleaseAWGQueues() {
	if !existsAWG(queueOwner) {
		return
	}
	f, e := lockJobs()
	if e != nil {
		return
	}
	defer f.Close()
	if s, e := loadAWG(); e == nil && s.matches() {
		_ = syncQueues(s, false)
	}
}

// The supervisor serializes these calls in its own worker. Keep read-only
// health polls out of lockJobs so normal LuCI edits can proceed. On drift,
// RestoreAWGFirewall locks and re-reads all bindings before any mutation.
func AWGRepairer() func(bool) bool {
	checked := false
	return func(present bool) bool {
		if present && checked {
			if !queuesEnabled() && !existsAWG(queueOwner) {
				return true
			}
			if s, e := loadAWG(); e == nil {
				switch queueStatus(s) {
				case "active", "idle":
					return true
				}
			}
		}
		ok := RestoreAWGFirewall(present)
		checked = ok && present
		return ok
	}
}
