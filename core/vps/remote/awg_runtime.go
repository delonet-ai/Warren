package remote

import (
	"encoding/json"
	"fmt"
	"net/netip"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"warren/core/lab"
)

const awgABI = "kernel-6.12.122~4efc194b1e2204eb1f0d7a0bab8995dc-r1 aarch64_generic "
const awgBase = "https://github.com/Slava-Shchipunov/awg-openwrt/releases/download/v25.12.7/"
const awgSuffix = "_v25.12.7_aarch64_generic_rockchip_armv8.apk"

var awgPins = map[string]string{
	"amneziawg-tools": "7fb4cf1de87367efd927b66cb54f1259f9e262ffb5121ae292acf9614abcdac2",
	"kmod-amneziawg":  "9eb4f72e825d6e731084d5ab7f430b3c9a1a8489147237be6b9db8290ab37e90",
}

const awgFW = "/usr/share/nftables.d/chain-pre/"
const awgFWFile = "20-warren-awg.nft"

func existsAWG(path string) bool { _, e := os.Lstat(path); return !os.IsNotExist(e) }
func freeAWGNetwork() bool {
	routes, e := localCommand(4, nil, "/sbin/ip", "-4", "route", "show", "table", "all")
	if e != nil {
		return false
	}
	subnet := netip.MustParsePrefix(awgNetwork + "0/24")
	for _, line := range strings.Split(routes, "\n") {
		fields := strings.Fields(line)
		for _, f := range fields {
			if f == "default" || f == "dev" || f == "via" {
				break
			}
			if p, e := netip.ParsePrefix(f); e == nil && p.Overlaps(subnet) {
				return false
			}
			if ip, e := netip.ParseAddr(f); e == nil && subnet.Contains(ip) {
				return false
			}
		}
	}
	return true
}
func canInstallAWG() bool {
	if hasAWG() || !executable(awgInit) || !lanPrefix().IsValid() || !freeAWGNetwork() {
		return false
	}
	for _, path := range []string{"/proc/net/udp", "/proc/net/udp6"} {
		data, err := os.ReadFile(path)
		if err != nil && !os.IsNotExist(err) {
			return false
		}
		port, _ := strconv.Atoi(awgPort)
		for _, line := range strings.Split(string(data), "\n") {
			parts := strings.Fields(line)
			if len(parts) > 1 && strings.HasSuffix(parts[1], fmt.Sprintf(":%04X", port)) {
				return false
			}
		}
	}
	for _, f := range []string{"/sys/class/net/awg0", qosFile, "/etc/init.d/warren-qos", awgFW + "input/" + awgFWFile, awgFW + "forward/" + awgFWFile} {
		if existsAWG(f) {
			return false
		}
	}
	if v, e := localCommand(3, nil, "/sbin/uci", "-q", "show", "network"); e != nil || strings.Contains(v, "network.awg0") || strings.Contains(v, "amneziawg_awg0") {
		return false
	}
	if v, e := localCommand(3, nil, "/usr/sbin/nft", "list", "tables"); e != nil || strings.Contains(v, "warren_qos") {
		return false
	}
	for _, name := range []string{"network", "firewall"} {
		if v, e := localCommand(2, nil, "/sbin/uci", "changes", name); e != nil || v != "" {
			return false
		}
	}
	rel, _ := os.ReadFile("/etc/openwrt_release")
	kernel, e := localCommand(5, nil, "/usr/bin/apk", "list", "-I", "kernel")
	return e == nil && strings.HasPrefix(kernel, awgABI) && strings.Contains(string(rel), "DISTRIB_RELEASE='25.12.7'") && strings.Contains(string(rel), "DISTRIB_TARGET='rockchip/armv8'")
}
func installAWGPackages() error {
	dir, e := os.MkdirTemp("/tmp", "warren-awg-")
	if e != nil {
		return errStore
	}
	defer os.RemoveAll(dir)
	files := []string{}
	for name, pin := range awgPins {
		file := name + awgSuffix
		dest := filepath.Join(dir, file)
		if _, e = localCommand(60, nil, "/bin/uclient-fetch", "-q", "-O", dest, awgBase+file); e != nil {
			return errArtifact
		}
		b, err := os.ReadFile(dest)
		if err != nil || len(b) > 1<<20 || digest(b) != pin {
			return errArtifact
		}
		files = append(files, dest)
	}
	// Only the two pinned local APKs are unsigned. All dependencies use normal
	// signature verification. The final install cannot fetch additional files.
	const apk = "/usr/bin/apk"
	if _, e = localCommand(100, nil, apk, "update"); e != nil {
		return errService
	}
	deps := []string{"add", "kmod-crypto-lib-chacha20poly1305", "kmod-crypto-lib-curve25519", "kmod-udptunnel4", "kmod-udptunnel6", "libqrencode", "qrencode"}
	if _, e = localCommand(120, nil, apk, deps...); e != nil {
		// A package mirror can interrupt one download mid-transaction.
		if _, e = localCommand(120, nil, apk, deps...); e != nil {
			return errService
		}
	}
	if _, e = localCommand(60, nil, apk, append([]string{"--no-network", "--allow-untrusted", "add"}, files...)...); e != nil {
		return errService
	}
	if !existsAWG("/sys/module/amneziawg") {
		if _, e = localCommand(6, nil, "/sbin/modprobe", "amneziawg"); e != nil {
			return errService
		}
	}
	return nil
}

func (s awgServer) fw(chain string) string {
	const prefix = "iifname \"awg0\" "
	var b strings.Builder
	if chain == "input" {
		b.WriteString("iifname != { \"lo\", \"br-lan\" } udp dport " + awgPort + " drop comment \"warren-awg-local\"\n")
		lan := lanIP()
		for _, c := range s.Clients {
			if c.mode() == "local" {
				continue
			}
			fmt.Fprintf(&b, "%sip saddr %s ip daddr %s meta l4proto { tcp, udp } th dport 1053 ct status dnat accept comment \"warren-awg-dns\"\n", prefix, c.Address, lan)
			fmt.Fprintf(&b, "%sip saddr %s meta mark & %s == %s meta l4proto { tcp, udp } accept comment \"warren-awg-tproxy\"\n", prefix, c.Address, lab.Mark, lab.Mark)
		}
		b.WriteString(prefix + "ip daddr " + awgGateway + " icmp type echo-request accept comment \"warren-awg-echo\"\n")
	} else {
		for _, p := range s.Clients {
			if p.Resource != "" {
				fmt.Fprintf(&b, "%soifname \"br-lan\" ip saddr %s ip daddr %s accept comment \"warren-awg-resource\"\n", prefix, p.Address, p.Resource)
			}
		}
		b.WriteString("oifname \"awg0\" ct state established,related accept comment \"warren-awg-reply\"\noifname \"awg0\" drop comment \"warren-awg-isolate\"\n")
	}
	b.WriteString(prefix + "drop comment \"warren-awg-" + chain + "\"\n")
	return b.String()
}

// Keep the same rules across fw4 reloads, but never reload fw4 during
// peer operations. nft applies both chain replacements as a single batch.
func awgBatch(chain, live, rules string) (string, error) {
	var batch strings.Builder
	for _, line := range strings.Split(live, "\n") {
		if !strings.Contains(line, `comment "warren-awg-`) {
			continue
		}
		_, h, ok := strings.Cut(line, "# handle ")
		id, e := strconv.ParseUint(strings.TrimSpace(h), 10, 64)
		if !ok || e != nil {
			return "", errConflict
		}
		fmt.Fprintf(&batch, "delete rule inet fw4 %s handle %d\n", chain, id)
	}
	lines := strings.Split(strings.TrimSpace(rules), "\n")
	for i := len(lines) - 1; i >= 0; i-- {
		if lines[i] != "" {
			fmt.Fprintf(&batch, "insert rule inet fw4 %s %s\n", chain, lines[i])
		}
	}
	return batch.String(), nil
}
func awgFirewallReady() bool {
	raw, err := localCommand(3, nil, "/usr/sbin/nft", "-j", "list", "chains")
	return err == nil && awgChainsReady([]byte(raw))
}

func awgChainsReady(raw []byte) bool {
	var data struct {
		NFTables []struct {
			Chain *struct{ Family, Table, Name string }
		}
	}
	if json.Unmarshal(raw, &data) != nil {
		return false
	}
	missing := map[string]bool{"fw4/input": true, "fw4/forward": true, "warren_qos/prerouting": true, "warren_qos/postrouting": true, "warren_qos/awg_in": true, "warren_qos/awg_dns": true}
	for _, item := range data.NFTables {
		if c := item.Chain; c != nil && c.Family == "inet" {
			delete(missing, c.Table+"/"+c.Name)
		}
	}
	return len(missing) == 0
}

// RestoreAWGFirewall returns false only while another service job owns
// the lock. A table observed missing may only be created exclusively.
func RestoreAWGFirewall(present bool) bool {
	if !hasAWG() || !existsAWG("/sys/class/net/awg0") {
		return true
	}
	lock, err := lockJobs()
	if err != nil {
		return err != errStale
	}
	defer lock.Close()
	s, err := loadAWG()
	if err != nil || !s.matches() {
		return true
	}
	if !present {
		if programAWGFirewall(&s, true) == nil && queuesEnabled() {
			_ = syncQueues(s, true)
		}
		return true
	}

	// Do not rebuild a live table during a hot update. Replace only
	// exact pairs of old managed rate rules in one nft transaction.
	live := make(map[string]string)
	for _, chain := range []string{"prerouting", "postrouting"} {
		live[chain], err = localCommand(3, nil, "/usr/sbin/nft", "-a", "list", "chain", "inet", "warren_qos", chain)
		if err != nil {
			return true
		}
	}
	if batch := awgLimitUpgrade(s.peers(), live); batch != "" {
		_, _ = localCommand(4, []byte(batch), "/usr/sbin/nft", "-f", "-")
	}
	if queuesEnabled() || existsAWG(queueOwner) {
		_ = syncQueues(s, queuesEnabled())
	}
	return true
}

func awgLimitUpgrade(peers []peer, live map[string]string) string {
	handles := make(map[string]uint64)
	for chain, rules := range live {
		for _, line := range strings.Split(rules, "\n") {
			rule, text, ok := strings.Cut(strings.TrimSpace(line), " # handle ")
			if !ok {
				continue
			}
			key := chain + " " + rule
			id, err := strconv.ParseUint(text, 10, 64)
			if _, duplicate := handles[key]; duplicate || err != nil {
				id = 0
			}
			handles[key] = id
		}
	}
	var batch strings.Builder
	for _, p := range peers {
		rate := qosBytes(p.Profile)
		if rate == 0 || !validPeer(p.Name, p.Address) {
			continue
		}
		var pair strings.Builder
		for _, path := range []struct{ chain, dev, dir string }{
			{"prerouting", "iifname", "saddr"}, {"postrouting", "oifname", "daddr"},
		} {
			match := fmt.Sprintf(`%s "awg0" ip %s %s limit rate over`, path.dev, path.dir, strings.TrimSuffix(p.Address, "/32"))
			end := fmt.Sprintf(`drop comment "warren_%s_%s_%s"`, p.Name, p.Profile, path.dir)
			old := fmt.Sprintf("%s %s %d kbytes/second %s", path.chain, match, rate/1000, end)
			id := handles[old]
			if id == 0 {
				pair.Reset()
				break
			}
			fmt.Fprintf(&pair, "replace rule inet warren_qos %s handle %d %s %d bytes/second %s\n", path.chain, id, match, rate, end)
		}
		batch.WriteString(pair.String())
	}
	return batch.String()
}

func programAWGFirewall(s *awgServer, createOnly bool) error {
	var batch strings.Builder
	for _, chain := range []string{"input", "forward"} {
		live, e := localCommand(4, nil, "/usr/sbin/nft", "-a", "list", "chain", "inet", "fw4", chain)
		if e != nil {
			return errService
		}
		rules := ""
		if s != nil {
			rules = s.fw(chain)
		}
		b, e := awgBatch(chain, live, rules)
		if e != nil {
			return e
		}
		batch.WriteString(b)
	}
	if s != nil {
		_, rules, e := qosBatch(s.peers(), Action{}, true, createOnly)
		if e != nil {
			return e
		}
		lan := lanPrefix()
		if !lan.IsValid() {
			return errConflict
		}
		batch.Write(rules)
		batch.WriteString(s.capture(lan.Addr().String()))
	}
	if batch.Len() == 0 {
		return nil
	}
	_, e := localCommand(6, []byte(batch.String()), "/usr/sbin/nft", "-f", "-")
	return e
}
func applyAWGFirewall(s awgServer) error {
	for _, chain := range []string{"input", "forward"} {
		dir := awgFW + chain
		if e := os.MkdirAll(dir, 0755); e != nil {
			return errStore
		}
		file := filepath.Join(dir, awgFWFile)
		want := s.fw(chain)
		if b, e := os.ReadFile(file); e == nil && string(b) == want {
			continue
		}
		if e := (&manager{home: dir}).store(awgFWFile, []byte(want)); e != nil {
			return e
		}
	}
	return programAWGFirewall(&s, false)
}
func (s awgServer) sync() error {
	// Keys travel by pipe, never via argv, logs, or shell expansion.
	if _, e := localCommand(5, []byte(s.config()), awgBin, "syncconf", "awg0", "/dev/stdin"); e != nil || !s.matches() {
		return errService
	}
	return nil
}
func changeAWG(old, next awgServer) error {
	if !old.matches() || !next.valid(lanPrefix()) {
		return errStale
	}
	// Remove a revoked key before releasing its address. Install firewall and
	// QoS before activating a new peer. A failed rollback closes the interface.
	apply := func() error {
		if len(next.Clients) < len(old.Clients) {
			if e := next.sync(); e != nil {
				return e
			}
		}
		if e := applyAWGFirewall(next); e != nil {
			return e
		}
		if queuesEnabled() || existsAWG(queueOwner) {
			if e := syncQueues(next, queuesEnabled()); e != nil && len(next.Clients) >= len(old.Clients) {
				return e
			}
		}
		if len(next.Clients) > len(old.Clients) {
			if e := next.sync(); e != nil {
				return e
			}
		}
		return next.save()
	}
	if e := apply(); e != nil {
		if applyAWGFirewall(old) != nil || old.sync() != nil || old.save() != nil {
			_ = ipAWG("link", "set", "awg0", "down")
			return errStore
		}
		if queuesEnabled() || existsAWG(queueOwner) {
			_ = syncQueues(old, queuesEnabled())
		}
		return e
	}
	return nil
}
func ipAWG(args ...string) error { _, e := localCommand(5, nil, "/sbin/ip", args...); return e }
func startAWG(s awgServer) error {
	if existsAWG("/sys/class/net/awg0") {
		if !s.matches() {
			return errConflict
		}
		if e := applyAWGFirewall(s); e != nil {
			return e
		}
		if queuesEnabled() || existsAWG(queueOwner) {
			_ = syncQueues(s, queuesEnabled())
		}
		return nil
	}
	if !freeAWGNetwork() || applyAWGFirewall(s) != nil {
		return errConflict
	}
	if e := ipAWG("link", "add", "awg0", "type", "amneziawg"); e != nil {
		return e
	}
	if ipAWG("link", "set", "dev", "awg0", "alias", awgTag) != nil || s.sync() != nil || ipAWG("addr", "add", awgGateway+"/24", "dev", "awg0") != nil || ipAWG("link", "set", "dev", "awg0", "mtu", "1380", "up") != nil {
		_ = ipAWG("link", "del", "awg0")
		return errService
	}
	if queuesEnabled() {
		_ = syncQueues(s, true)
	}
	return nil
}
func installAWG() error {
	if !canInstallAWG() {
		return errConflict
	}
	if e := installAWGPackages(); e != nil {
		return e
	}
	s, e := makeAWG()
	if e != nil || !canInstallAWG() || !s.valid(lanPrefix()) || os.Mkdir(awgHome, 0700) != nil {
		return errConflict
	}
	if s.save() == nil {
		persisted, e := loadAWG()
		if e == nil && persisted.config() == s.config() && startAWG(s) == nil {
			if _, e = localCommand(6, nil, awgInit, "enable"); e == nil {
				return nil
			}
			if s.matches() {
				_ = ipAWG("link", "del", "awg0")
			}
		}
	}
	// No previous interface, profile, QoS table or includes passed preflight.
	for _, chain := range []string{"input", "forward"} {
		os.Remove(awgFW + chain + "/" + awgFWFile)
	}
	_ = programAWGFirewall(nil, false)
	localCommand(5, nil, "/usr/sbin/nft", "delete", "table", "inet", "warren_qos")
	os.Remove(awgFile)
	os.Remove(awgHome)
	return errService
}
func AWGService(op string) error {
	f, e := lockJobs()
	if e != nil {
		return e
	}
	defer f.Close()
	s, e := loadAWG()
	if e != nil {
		return e
	}
	switch op {
	case "start":
		return startAWG(s)
	case "stop":
		if !s.matches() {
			return errConflict
		}
		if existsAWG(queueOwner) && syncQueues(s, false) != nil {
			return errService
		}
		if e = ipAWG("link", "del", "awg0"); e != nil {
			return e
		}
		_, e = localCommand(5, nil, "/usr/sbin/nft", "delete", "table", "inet", "warren_qos")
		return e
	}
	return errTarget
}

// The binaries from the two pinned 25.12.7 packages can already be installed
// on a replacement board. A clean profile does not imply a clean package set.
func installedAWGPackages() bool {
	if !existsAWG("/sys/module/amneziawg") || !executable("/usr/bin/qrencode") || !executable("/usr/bin/awg") {
		return false
	}
	for path, pin := range map[string]string{
		"/usr/bin/awg":                       "93c5892747038954a3291ea54c6092baa74d03be6ef8ec68719b6ad69dbcaab6",
		"/lib/modules/6.12.122/amneziawg.ko": "ef6891544fbe877746ca26b6395b6aa84c23250939232a6b1e2613a0cf4f94d4",
	} {
		st, e := os.Lstat(path)
		if e != nil || !st.Mode().IsRegular() || st.Size() > 1<<20 {
			return false
		}
		b, e := os.ReadFile(path)
		if e != nil || digest(b) != pin {
			return false
		}
	}
	return true
}
