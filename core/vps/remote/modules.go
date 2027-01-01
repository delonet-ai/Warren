package remote

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/netip"
	"os"
	"os/exec"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	"warren/core/lab"
	"warren/core/vivpn"
)

const (
	vpnTool    = "/usr/bin/vivpn"
	remoteTool = "/usr/bin/warren-remote-agent"
	botService = "/etc/init.d/warren-tg-bot"
	qosFile    = "/etc/warren/amnezia-qos.tsv"
)

var clientName = regexp.MustCompile(`^[a-zA-Z0-9_.-]{1,32}$`)
var qosProfiles = map[string]string{"standard": "cs0", "priority": "cs5", "bulk": "cs1", "limit_1mbit": "cs0", "limit_10mbit": "cs0"}

type peer struct {
	Name    string `json:"name"`
	Address string `json:"address"`
	Profile string `json:"profile"`
}

func (a Action) validModule() bool {
	if strings.HasPrefix(a.Op, "awg-") {
		return validAWGAction(a)
	}
	if a.Op == "qos" {
		return clientName.MatchString(a.Client) && (a.Profile == "off" || qosProfiles[a.Profile] != "")
	}
	if a.Client != "" || a.Profile != "" {
		return false
	}
	switch a.Op {
	case "vpn-auto-on", "vpn-auto-off", "vpn-prepare", "vpn-install", "vpn-up", "vpn-down", "poll", "remote-start", "remote-stop", "bot-restart":
		return true
	}
	return false
}
func executable(path string) bool {
	st, e := os.Stat(path)
	return e == nil && st.Mode().IsRegular() && st.Mode()&0111 != 0 && st.Mode()&0022 == 0
}

// The caller can select a capability, never a binary or an argument list.
func localCommand(secs int, stdin []byte, path string, args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), time.Duration(secs)*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, path, args...)
	cmd.Stdin = bytes.NewReader(stdin)
	cmd.Env = []string{"PATH=/usr/sbin:/usr/bin:/sbin:/bin", "HOME=/root", "LC_ALL=C"}
	out, e := cmd.Output()
	if e != nil || len(out) > 128<<10 {
		return "", errService
	}
	return strings.TrimSpace(string(out)), nil
}
func vpnState() string {
	if !executable(vpnTool) {
		return "absent"
	}
	caps, e := localCommand(2, nil, vpnTool, "capabilities")
	if e != nil || !strings.Contains("\n"+caps+"\n", "\nstate-v1\n") {
		return "unknown"
	}
	v, e := localCommand(12, nil, vpnTool, "state")
	if e != nil || v != "up" && v != "down" {
		return "unknown"
	}
	return v
}
func validPeer(name, addr string) bool {
	ip, e := netip.ParsePrefix(addr)
	return e == nil && ip.Addr().Is4() && ip.Addr().IsGlobalUnicast() && ip.Bits() == 32 && clientName.MatchString(name)
}
func qosPeers(data []byte) (map[string]peer, error) {
	out := map[string]peer{}
	used := map[string]bool{}
	for _, line := range strings.Split(strings.TrimSuffix(string(data), "\n"), "\n") {
		if line == "" {
			continue
		}
		x := strings.Split(line, "\t")
		if len(x) != 3 || !validPeer(x[0], x[1]) || qosProfiles[x[2]] == "" || out[x[0]].Name != "" || used[x[1]] {
			return nil, errConflict
		}
		out[x[0]] = peer{x[0], x[1], x[2]}
		used[x[1]] = true
	}
	return out, nil
}
func awgPeers() ([]peer, []byte, error) {
	if _, e := os.Stat("/sys/class/net/awg0"); e != nil {
		return nil, nil, errTarget
	}
	get := func(field string) (string, error) {
		return localCommand(2, nil, "/sbin/uci", "-q", "get", "network."+field)
	}
	if v, e := get("awg0.proto"); e != nil || v != "amneziawg" {
		return nil, nil, errTarget
	}
	if v, e := localCommand(2, nil, "/sbin/uci", "-q", "changes", "network"); e != nil || v != "" {
		return nil, nil, errConflict
	}
	var data []byte
	if _, e := os.Lstat(qosFile); !os.IsNotExist(e) {
		if !private(qosFile, false) {
			return nil, nil, errStore
		}
		data, e = os.ReadFile(qosFile)
		if e != nil || len(data) > 64<<10 {
			return nil, nil, errStore
		}
	}
	assigned, e := qosPeers(data)
	if e != nil {
		return nil, nil, e
	}
	names := map[string]bool{}
	ips := map[string]bool{}
	peers := []peer{}
	for i := 0; i < 128; i++ {
		sec := fmt.Sprintf("@amneziawg_awg0[%d]", i)
		if _, e = get(sec); e != nil {
			if len(assigned) > 0 {
				return nil, nil, errConflict
			}
			return peers, data, nil
		}
		name, e := get(sec + ".description")
		if e != nil || name == "" {
			name, _ = get(sec + ".name")
		}
		ip, _ := get(sec + ".allowed_ips")
		if !validPeer(name, ip) || names[name] || ips[ip] {
			return nil, nil, errConflict
		}
		names[name] = true
		ips[ip] = true
		p := peer{name, ip, "off"}
		if old, ok := assigned[name]; ok {
			if old.Address != ip {
				return nil, nil, errConflict
			}
			p.Profile = old.Profile
			delete(assigned, name)
		}
		peers = append(peers, p)
	}
	return nil, nil, errConflict
}

// Summarize handshakes without returning peer keys or endpoints.
func recentPeers(lines string, now int64) (int, bool) {
	count := 0
	for _, line := range strings.Split(lines, "\n") {
		if line == "" {
			continue
		}
		fields := strings.Fields(line)
		if len(fields) != 2 {
			return 0, false
		}
		stamp, e := strconv.ParseInt(fields[1], 10, 64)
		if e != nil || stamp < 0 {
			return 0, false
		}
		if stamp > 0 && stamp <= now && now-stamp <= 180 {
			count++
		}
	}
	return count, true
}
func moduleStatus() map[string]any {
	var peers []peer
	var e error
	var managed awgServer
	owned := hasAWG()
	if owned {
		managed, e = loadAWG()
		if e == nil && !managed.matches() {
			e = errConflict
		}
		if e == nil {
			peers = managed.peers()
		}
	} else {
		peers, _, e = awgPeers()
	}
	awg := "ready"
	if e != nil {
		awg = "unknown"
		if os.IsNotExist(statErr("/sys/class/net/awg0")) {
			awg = "absent"
		}
	}
	m := map[string]any{"awg": awg, "peers": peers, "qos": e == nil && executable("/etc/init.d/warren-qos") && executable("/usr/sbin/nft"), "vivpn": vpnState(), "seed": private("/etc/openconnect/totp-vpn-corp.seed", false), "telegram": executable(botService), "remote": executable(remoteTool)}
	if owned {
		m["awg_managed"] = true
		m["qos"] = e == nil
		if e == nil {
			m["resources"] = managed.resources()
			m["awg_routes"] = managed.routes()
			m["queues_enabled"] = queuesEnabled()
			m["queue_state"] = queueStatus(managed)
			m["awg_endpoint"] = lanIP()
			ready := awgFirewallReady()
			m["awg_firewall_ready"] = ready
			m["qos"] = ready
			m["awg_split_ready"] = ready && lab.AWGAvailable(lanIP())
		}
	} else if awg == "absent" {
		m["awg_installable"] = canInstallAWG()
	}
	if vivpn.Media() {
		m["media"] = true
	}
	if vivpn.Owned() {
		m["plugin"] = true
		m["seed"] = vivpn.Configured()
		m["backend"] = vivpn.Backend()
		m["autostart"] = vivpn.Auto()
		m["boot_supported"] = vivpn.BootSupported()
	}
	if awg == "ready" && executable("/usr/bin/awg") {
		if lines, e := localCommand(2, nil, "/usr/bin/awg", "show", "awg0", "latest-handshakes"); e == nil {
			if n, ok := recentPeers(lines, time.Now().Unix()); ok {
				m["recent_peers"] = n
				if owned {
					m["awg_handshakes"] = managed.handshakes(lines)
				}
			}
		}
	}
	if m["remote"] == true {
		m["tunnel"] = remoteState()
	}
	return m
}
func remoteState() string {
	v, e := localCommand(3, nil, remoteTool, "status")
	if e != nil {
		return "unknown"
	}
	for _, line := range strings.Split(v, "\n") {
		switch line {
		case "TUNNEL_STATUS=up":
			return "up"
		case "TUNNEL_STATUS=down":
			return "down"
		}
	}
	return "unknown"
}
func statErr(path string) error { _, e := os.Stat(path); return e }
func moduleBinding(a Action) (string, error) {
	if !a.validModule() {
		return "", errTarget
	}
	if strings.HasPrefix(a.Op, "awg-") || a.Op == "qos" && hasAWG() {
		return awgBinding(a)
	}
	m := moduleStatus()
	switch a.Op {
	case "qos":
		ok := false
		for _, v := range m["peers"].([]peer) {
			if v.Name == a.Client && v.Profile != a.Profile {
				ok = true
			}
		}
		if !ok || m["qos"] != true {
			return "", errTarget
		}
	case "vpn-prepare":
		if m["plugin"] != true || m["media"] != true || m["backend"] != false {
			return "", errTarget
		}
	case "vpn-install":
		if m["vivpn"] != "absent" {
			return "", errTarget
		}
	case "vpn-auto-on":
		if m["plugin"] != true || m["seed"] != true || m["boot_supported"] != true || m["autostart"] != false {
			return "", errTarget
		}
	case "vpn-auto-off":
		if m["autostart"] != true {
			return "", errTarget
		}
	case "vpn-up":
		if m["vivpn"] != "down" || m["seed"] != true {
			return "", errTarget
		}
	case "vpn-down":
		if m["vivpn"] != "up" {
			return "", errTarget
		}
	case "bot-restart":
		if m["telegram"] != true {
			return "", errTarget
		}
	case "remote-start", "remote-stop":
		if a.Op == "remote-start" && m["tunnel"] != "down" || a.Op == "remote-stop" && m["tunnel"] != "up" {
			return "", errStale
		}
	case "poll":
		if m["remote"] != true {
			return "", errTarget
		}
	}
	delete(m, "recent_peers")
	delete(m, "awg_handshakes")
	b, _ := json.Marshal(m)
	return digest(b), nil
}
func applyModule(a Action) error {
	if !a.validModule() {
		return errTarget
	}
	if strings.HasPrefix(a.Op, "awg-") || a.Op == "qos" && hasAWG() {
		return applyAWG(a)
	}
	switch a.Op {
	case "qos":
		return updateQoS(a)
	case "vpn-install":
		if e := vivpn.Install(); e != nil {
			return e
		}
		if vivpn.Media() && !vivpn.Backend() {
			return vivpn.Prepare()
		}
		return nil
	case "vpn-prepare":
		return vivpn.Prepare()
	case "vpn-auto-on", "vpn-auto-off":
		return vivpn.SetAuto(a.Op == "vpn-auto-on")
	case "vpn-up", "vpn-down":
		want := strings.TrimPrefix(a.Op, "vpn-")
		// Single attempt, no OTP accepted, stored or repeated by Warren.
		if _, e := localCommand(115, nil, vpnTool, want); e != nil {
			return errService
		}
		if vivpn.Owned() {
			deadline := time.Now().Add(80 * time.Second)
			for time.Now().Before(deadline) {
				if vpnState() == want {
					return nil
				}
				time.Sleep(time.Second)
			}
			return errService
		}
		if vpnState() != want {
			return errService
		}
		return nil
	case "bot-restart":
		_, e := localCommand(20, nil, botService, "restart")
		return e
	case "remote-start", "remote-stop":
		want := "up"
		if a.Op == "remote-stop" {
			want = "down"
		}
		if _, e := localCommand(45, nil, remoteTool, strings.TrimPrefix(a.Op, "remote-")); e != nil || remoteState() != want {
			return errService
		}
		return nil
	case "poll":
		_, e := localCommand(60, nil, remoteTool, "poll")
		return e
	}
	return errTarget
}

// Replace the legacy Warren-owned table in one nft transaction. Preserve
// every other peer, DSCP and both directions of each bandwidth limit.
func qosChange(peers []peer, a Action) ([]byte, []byte, error) {
	return buildQoS(peers, a, false)
}
func buildQoS(peers []peer, a Action, owned bool) ([]byte, []byte, error) {
	return qosBatch(peers, a, owned, false)
}
func qosBytes(profile string) int {
	switch profile {
	case "limit_1mbit":
		return 125_000
	case "limit_10mbit":
		return 1_250_000
	}
	return 0
}

func qosBatch(peers []peer, a Action, owned, createOnly bool) ([]byte, []byte, error) {
	var file, rules bytes.Buffer
	found := owned && a.Client == ""
	if createOnly {
		rules.WriteString("create table inet warren_qos\n")
	} else {
		rules.WriteString("add table inet warren_qos\ndelete table inet warren_qos\nadd table inet warren_qos\n")
	}
	rules.WriteString("add chain inet warren_qos prerouting { type filter hook prerouting priority mangle; policy accept; }\n")
	if owned {
		rules.WriteString("add chain inet warren_qos postrouting { type filter hook postrouting priority mangle; policy accept; }\n")
	}
	for _, p := range peers {
		if p.Name == a.Client {
			p.Profile = a.Profile
			found = true
		}
		if p.Profile == "off" {
			continue
		}
		if !validPeer(p.Name, p.Address) || qosProfiles[p.Profile] == "" {
			return nil, nil, errTarget
		}
		fmt.Fprintf(&file, "%s\t%s\t%s\n", p.Name, p.Address, p.Profile)
		ip := strings.TrimSuffix(p.Address, "/32")
		ingress := ""
		if owned {
			ingress = "iifname awg0 "
		}
		fmt.Fprintf(&rules, "add rule inet warren_qos prerouting %sip saddr %s ip dscp set %s comment \"warren_%s_%s\"\n", ingress, ip, qosProfiles[p.Profile], p.Name, p.Profile)
		// Profiles use decimal Mbit/s. nft interprets kbytes as 1024 bytes.
		if rate := qosBytes(p.Profile); rate != 0 {
			for _, dir := range []string{"saddr", "daddr"} {
				chain := "prerouting " + ingress
				if owned && dir == "daddr" {
					chain = "postrouting oifname awg0 "
				}
				fmt.Fprintf(&rules, "add rule inet warren_qos %sip %s %s limit rate over %d bytes/second drop comment \"warren_%s_%s_%s\"\n", chain, dir, ip, rate, p.Name, p.Profile, dir)
			}
		}
	}
	if !found {
		return nil, nil, errTarget
	}
	return file.Bytes(), rules.Bytes(), nil
}
func updateQoS(a Action) error {
	peers, old, e := awgPeers()
	if e != nil {
		return e
	}
	data, rules, e := qosChange(peers, a)
	if e != nil {
		return e
	}
	if _, e = localCommand(5, rules, "/usr/sbin/nft", "-c", "-f", "-"); e != nil {
		return e
	}
	check, raw, e := awgPeers()
	if e != nil || !bytes.Equal(raw, old) || !slices.Equal(check, peers) {
		return errStale
	}
	store := manager{home: "/etc/warren"}
	if e = store.store("amnezia-qos.tsv", data); e != nil {
		return e
	}
	if _, e = localCommand(5, rules, "/usr/sbin/nft", "-f", "-"); e != nil {
		if store.store("amnezia-qos.tsv", old) != nil {
			return errStore
		}
		return e
	}
	return nil
}

// ConfigureVPN forwards a write-only request over stdin. It must never be part
// of Action, a job record, the overview or the review journal.
func ConfigureVPN(payload string) bool {
	f, e := lockJobs()
	if e != nil {
		return false
	}
	defer f.Close()
	if !vivpn.Owned() || len(payload) > 4096 {
		return false
	}
	_, e = localCommand(4, []byte(payload), vpnTool, "configure")
	return e == nil
}
