package remote

import (
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"math/big"
	"net"
	"net/netip"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"warren/core/lab"
	"warren/core/routing"
)

const (
	awgHome    = "/etc/warren/awg"
	awgFile    = awgHome + "/server.json"
	awgBin     = "/usr/bin/awg"
	awgInit    = "/etc/init.d/warren-awg"
	awgNetwork = "172.27.86."
	awgGateway = awgNetwork + "1"
	awgPort    = "51871"
	awgTag     = "warren-client-v1"
)

type awgClient struct {
	Route    string    `json:"Route,omitempty"`
	Rules    []AWGRule `json:"Rules,omitempty"`
	Name     string    `json:"Name"`
	Address  string    `json:"Address"`
	Public   string    `json:"Public"`
	PSK      string    `json:"PSK"`
	Profile  string    `json:"Profile"`
	Resource string    `json:"Resource"`
}
type awgServer struct {
	Private string      `json:"Private"`
	Public  string      `json:"Public"`
	Params  [9]int      `json:"Params"`
	Clients []awgClient `json:"Clients"`
}

var awgKeys = []string{"Jc", "Jmin", "Jmax", "S1", "S2", "H1", "H2", "H3", "H4"}

func hasAWG() bool { _, err := os.Lstat(awgHome); return !os.IsNotExist(err) }
func validAWGAction(a Action) bool {
	if a.Profile != "" || !validAWGRoutes(a.Route, a.Rules) || a.Op == "awg-route" && a.Route == "" {
		return false
	}
	switch a.Op {
	case "awg-install", "awg-queues-on", "awg-queues-off":
		return a.Client == "" && a.Resource == ""
	case "awg-create", "awg-revoke", "awg-route":
		if !clientName.MatchString(a.Client) || a.Client == "." || a.Client == ".." {
			return false
		}
		if a.Resource == "" {
			return true
		}
		ip, err := netip.ParseAddr(a.Resource)
		return a.Op == "awg-create" && err == nil && ip.Is4() && ip.IsPrivate()
	}
	return false
}
func lanPrefix() netip.Prefix {
	dev, err := net.InterfaceByName("br-lan")
	if err != nil {
		return netip.Prefix{}
	}
	list, _ := dev.Addrs()
	var found netip.Prefix
	for _, addr := range list {
		if p, e := netip.ParsePrefix(addr.String()); e == nil && p.Addr().Is4() && p.Addr().IsPrivate() {
			if found.IsValid() {
				return netip.Prefix{}
			}
			found = p
		}
	}
	return found
}
func lanIP() string { return lanPrefix().Addr().String() }
func inLAN(p netip.Prefix, s string) bool {
	ip, e := netip.ParseAddr(s)
	if e != nil || !ip.Is4() || !ip.IsPrivate() || !p.Contains(ip) || ip == p.Addr() || ip == p.Masked().Addr() {
		return false
	}
	n := ip.As4()
	for i := p.Bits(); i < 32; i++ {
		if n[i/8]&(128>>(i%8)) == 0 {
			return true
		}
	}
	return false
}
func awgKey(k string) bool {
	b, err := base64.StdEncoding.Strict().DecodeString(k)
	return len(k) == 44 && err == nil && len(b) == 32
}
func awgCall(args ...string) (string, error) { return localCommand(5, nil, awgBin, args...) }
func generateAWG() (string, string, error) {
	priv, err := awgCall("genkey")
	if err != nil || !awgKey(priv) {
		return "", "", errService
	}
	pub, err := localCommand(4, []byte(priv+"\n"), awgBin, "pubkey")
	if err != nil || !awgKey(pub) {
		return "", "", errService
	}
	return priv, pub, nil
}
func makeAWG() (awgServer, error) {
	priv, pub, e := generateAWG()
	if e != nil {
		return awgServer{}, e
	}
	s := awgServer{Private: priv, Public: pub, Clients: []awgClient{}}
	for i, b := range [][2]int{{4, 8}, {40, 90}, {110, 850}, {15, 65}, {125, 150}, {5, 2147483647}, {5, 2147483647}, {5, 2147483647}, {5, 2147483647}} {
		for {
			n, e := rand.Int(rand.Reader, big.NewInt(int64(b[1]-b[0]+1)))
			if e != nil {
				return s, errService
			}
			x := int(n.Int64()) + b[0]
			if i < 5 || !slices.Contains(s.Params[5:i], x) {
				s.Params[i] = x
				break
			}
		}
	}
	return s, nil
}
func (s awgServer) params() string {
	var b strings.Builder
	for i, k := range awgKeys {
		fmt.Fprintf(&b, "%s = %d\n", k, s.Params[i])
	}
	return b.String()
}
func (s awgServer) config() string {
	var b strings.Builder
	fmt.Fprintf(&b, "[Interface]\nPrivateKey = %s\nListenPort = %s\n%s", s.Private, awgPort, s.params())
	for _, c := range s.Clients {
		fmt.Fprintf(&b, "\n[Peer]\nPublicKey = %s\nPresharedKey = %s\nAllowedIPs = %s\n", c.Public, c.PSK, c.Address)
	}
	return b.String()
}
func (s awgServer) clientConfig(c awgClient, key, host string) string {
	routes := awgGateway + "/32"
	if c.Resource != "" {
		routes += ", " + c.Resource + "/32"
	}
	params := s.params()
	if c.mode() != "local" {
		routes = "0.0.0.0/0, ::/0"
		params += "DNS = " + awgGateway + "\n"
	}
	return fmt.Sprintf("[Interface]\nPrivateKey = %s\nAddress = %s\n%s\n[Peer]\nPublicKey = %s\nPresharedKey = %s\nEndpoint = %s:%s\nAllowedIPs = %s\nPersistentKeepalive = 25\n", key, c.Address, params, s.Public, c.PSK, host, awgPort, routes)
}
func (s awgServer) nextIP(reserved ...map[string]bool) string {
	for i := 2; i <= 254; i++ {
		ip := fmt.Sprintf("%s%d/32", awgNetwork, i)
		if (len(reserved) == 0 || !reserved[0][ip]) && !slices.ContainsFunc(s.Clients, func(p awgClient) bool { return p.Address == ip }) {
			return ip
		}
	}
	return ""
}
func (s awgServer) peers() []peer {
	out := []peer{}
	for _, p := range s.Clients {
		out = append(out, peer{p.Name, p.Address, p.Profile})
	}
	return out
}
func (s awgServer) index(name string) int {
	return slices.IndexFunc(s.Clients, func(c awgClient) bool { return c.Name == name })
}
func (s awgServer) valid(lan netip.Prefix) bool {
	if s.Clients == nil || !lan.IsValid() || !awgKey(s.Public) || !awgKey(s.Private) || len(s.Clients) > 128 {
		return false
	}
	for i, n := range s.Params {
		if n <= 0 || i >= 5 && (n <= 4 || slices.Contains(s.Params[5:i], n)) {
			return false
		}
	}
	if s.Params[1] >= s.Params[2] || s.Params[3]+56 == s.Params[4] {
		return false
	}
	seen := map[string]bool{s.Public: true}
	for _, c := range s.Clients {
		if !validAWGRoutes(c.Route, c.Rules) || !validPeer(c.Name, c.Address) || !strings.HasPrefix(c.Address, awgNetwork) || c.Address == awgGateway+"/32" || c.Address == awgNetwork+"0/32" || c.Address == awgNetwork+"255/32" || !awgKey(c.Public) || !awgKey(c.PSK) || c.Profile != "off" && qosProfiles[c.Profile] == "" || c.Resource != "" && !inLAN(lan, c.Resource) {
			return false
		}
		for _, v := range []string{c.Name, c.Address, c.Public} {
			if seen[v] {
				return false
			}
			seen[v] = true
		}
	}
	return true
}
func loadAWG() (s awgServer, err error) {
	if !private(awgHome, true) {
		return s, errStore
	}
	b, e := read(awgFile, 192<<10)
	if e != nil || routing.DecodeObject(b, &s) != nil || !s.valid(lanPrefix()) {
		return s, errStore
	}
	return s, nil
}
func (s awgServer) save() error {
	b, e := json.Marshal(s)
	if e != nil {
		return errStore
	}
	return (&manager{home: awgHome}).store(filepath.Base(awgFile), b)
}
func (s awgServer) matches() bool {
	tag, e := os.ReadFile("/sys/class/net/awg0/ifalias")
	if e != nil || strings.TrimSpace(string(tag)) != awgTag {
		return false
	}
	pub, e := awgCall("show", "awg0", "public-key")
	if e != nil || pub != s.Public {
		return false
	}
	port, e := awgCall("show", "awg0", "listen-port")
	if e != nil || port != awgPort {
		return false
	}
	list, e := awgCall("show", "awg0", "allowed-ips")
	if e != nil {
		return false
	}
	fields := strings.Fields(list)
	if len(fields) != len(s.Clients)*2 {
		return false
	}
	for _, p := range s.Clients {
		idx := slices.Index(fields, p.Public)
		if idx < 0 || idx%2 != 0 || fields[idx+1] != p.Address {
			return false
		}
	}
	live, e := awgCall("showconf", "awg0")
	if e != nil {
		return false
	}
	return s.sameConfig(live)
}
func (s awgServer) sameConfig(live string) bool {
	// Ignore runtime endpoints and timers, compare the actual secret material
	// and obfuscation parameters before changing a live interface.
	fields := map[string]string{}
	pub := ""
	for _, line := range strings.Split(live, "\n") {
		key, v, ok := strings.Cut(line, " = ")
		if !ok {
			continue
		}
		if key == "PublicKey" {
			pub = v
		}
		if key == "PresharedKey" {
			key += pub
		}
		fields[key] = v
	}
	if fields["PrivateKey"] != s.Private {
		return false
	}
	for i, k := range awgKeys {
		if fields[k] != strconv.Itoa(s.Params[i]) {
			return false
		}
	}
	for _, c := range s.Clients {
		if fields["PresharedKey"+c.Public] != c.PSK {
			return false
		}
	}
	return true
}

// Only project names and timestamps. Public keys stay inside the adapter.
func (s awgServer) handshakes(lines string) map[string]int64 {
	result := map[string]int64{}
	byKey := map[string]string{}
	for _, p := range s.Clients {
		byKey[p.Public] = p.Name
	}
	for _, line := range strings.Split(lines, "\n") {
		fields := strings.Fields(line)
		if len(fields) != 2 {
			continue
		}
		ts, e := strconv.ParseInt(fields[1], 10, 64)
		if name, ok := byKey[fields[0]]; ok && e == nil && ts > 0 {
			result[name] = ts
		}
	}
	return result
}
func (s awgServer) resources() map[string]string {
	r := map[string]string{}
	for _, p := range s.Clients {
		if p.Resource != "" {
			r[p.Name] = p.Resource
		}
	}
	return r
}
func (s awgServer) allows(a Action, lan netip.Prefix) bool {
	idx := s.index(a.Client)
	switch a.Op {
	case "awg-create":
		return len(s.Clients) < 128 && idx < 0 && (a.Resource == "" || inLAN(lan, a.Resource))
	case "awg-route":
		return idx >= 0 && (s.Clients[idx].mode() != a.Route || !slices.Equal(s.Clients[idx].Rules, a.Rules))
	case "awg-revoke":
		return idx >= 0
	case "awg-queues-on":
		return !existsAWG(queueFlag)
	case "awg-queues-off":
		return queuesEnabled()
	case "qos":
		return idx >= 0 && s.Clients[idx].Profile != a.Profile
	}
	return false
}
func awgBinding(a Action) (string, error) {
	if a.Op == "awg-install" && canInstallAWG() {
		return digest([]byte("awg-install:" + lanIP())), nil
	}
	if a.Route != "" && a.Route != "local" && !lab.AWGAvailable(lanIP()) {
		return "", errConflict
	}
	s, e := loadAWG()
	if e != nil || !s.matches() || !s.allows(a, lanPrefix()) {
		return "", errConflict
	}
	if a.Op == "awg-route" {
		reserved, err := lab.AWGReserved()
		if err != nil || reserved[s.Clients[s.index(a.Client)].Address] {
			return "", errConflict
		}
	}
	b, _ := json.Marshal(s)
	return digest(append(b, lanIP()+strconv.FormatBool(queuesEnabled())...)), nil
}
func createAWG(a Action) (map[string]any, error) {
	s, e := loadAWG()
	if e != nil || !s.allows(a, lanPrefix()) {
		return nil, errStale
	}
	key, pub, e := generateAWG()
	if e != nil {
		return nil, e
	}
	psk, e := awgCall("genpsk")
	if e != nil || !awgKey(psk) {
		return nil, errService
	}
	reserved, e := lab.AWGReserved()
	if e != nil {
		return nil, e
	}
	addr := s.nextIP(reserved)
	if addr == "" {
		return nil, errConflict
	}
	c := awgClient{Name: a.Client, Address: addr, Public: pub, PSK: psk, Profile: "off", Resource: a.Resource, Route: a.Route, Rules: a.Rules}
	conf := s.clientConfig(c, key, lanIP())
	qr, e := localCommand(5, []byte(conf), "/usr/bin/qrencode", "-t", "SVG", "--svg-path", "-o", "-")
	if e != nil || !strings.Contains(qr, "<svg") {
		return nil, errService
	}
	next := s
	next.Clients = append(slices.Clone(s.Clients), c)
	if err := changeAWG(s, next); err != nil {
		return nil, err
	}
	return map[string]any{"profile": conf, "qr": base64.StdEncoding.EncodeToString([]byte(qr))}, nil
}
func applyAWG(a Action) error {
	if a.Op == "awg-install" {
		return installAWG()
	}
	s, err := loadAWG()
	if err != nil || !s.allows(a, lanPrefix()) {
		return errStale
	}
	if a.Op == "awg-queues-on" || a.Op == "awg-queues-off" {
		return toggleQueues(s, a.Op == "awg-queues-on")
	}
	next := s
	next.Clients = slices.Clone(s.Clients)
	i := s.index(a.Client)
	switch a.Op {
	case "awg-route":
		next.Clients[i].Route = a.Route
		next.Clients[i].Rules = a.Rules
	case "awg-revoke":
		next.Clients = slices.Delete(next.Clients, i, i+1)
	case "qos":
		next.Clients[i].Profile = a.Profile
	default:
		return errTarget
	}
	return changeAWG(s, next)
}
