// Package lab implements an explicit W2 development controller for an isolated
// OpenWrt router. It is not a production apply/upgrade or cold-boot guarantee.
package lab

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"net"
	"net/netip"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"warren/core/routing"
)

const Table = "warren_w2"
const Mark = "0x40000000"
const RouteTable = "602"
const Priority = "11000"
const Proto = "186"
const PatchedEngineVersion = "v1.19.34-warren.2"

type Target struct {
	IP   string `json:"ip"`
	Port int    `json:"port"`
	Host string `json:"host,omitempty"`
}
type Spec struct {
	Version        int               `json:"version"`
	Mode           string            `json:"mode"`
	Token          string            `json:"token"`
	WANInterface   string            `json:"wan_interface"`
	ExpectedWANMAC string            `json:"expected_wan_mac"`
	LANIP          string            `json:"lan_ip"`
	LANPrefix      string            `json:"lan_prefix"`
	Interfaces     []string          `json:"interfaces"`
	Sources        []string          `json:"sources"`
	EngineSHA256   string            `json:"engine_sha256"`
	EngineVersion  string            `json:"engine_version,omitempty"`
	Artifacts      map[string]string `json:"artifacts"`
	Targets        []Target          `json:"targets"`
	BootstrapDNS   []string          `json:"bootstrap_dns,omitempty"`
}
type PrepareOptions struct {
	Model, Lists, Credentials, Output, Engine, EngineSHA256, EngineVersion, WANInterface, WANMAC, LANIP, LANPrefix, BootstrapGroup string
	EndpointAddresses                                                                                                              map[string]string
}

func (s Spec) engineVersion() string {
	if s.EngineVersion == "" {
		return routing.EngineVersion
	}
	return s.EngineVersion
}

var ifName = regexp.MustCompile(`^[a-zA-Z0-9_.:-]{1,15}$`)
var hex256 = regexp.MustCompile(`^[0-9a-f]{64}$`)
var tokenPattern = regexp.MustCompile(`^[0-9a-f]{32}$`)

func failure(code int, s string) error { return &routing.Error{Code: code, Message: s} }
func pretty(v any) []byte              { b, _ := json.MarshalIndent(v, "", "  "); return append(b, '\n') }
func digest(b []byte) string           { h := sha256.Sum256(b); return hex.EncodeToString(h[:]) }
func (s Spec) Validate() error {
	if s.engineVersion() != routing.EngineVersion && s.engineVersion() != PatchedEngineVersion {
		return failure(2, "неподдержанная сборка движка для lab")
	}
	ip, e := netip.ParseAddr(s.LANIP)
	p, pe := netip.ParsePrefix(s.LANPrefix)
	mac, me := net.ParseMAC(s.ExpectedWANMAC)
	if s.Version != 1 || s.Mode != "isolated-w2-lab" || !tokenPattern.MatchString(s.Token) || !ifName.MatchString(s.WANInterface) || me != nil || len(mac) != 6 || e != nil || !ip.Is4() || ip.IsLoopback() || pe != nil || !p.Addr().Is4() || p.Masked().String() != s.LANPrefix || !p.Contains(ip) || !hex256.MatchString(s.EngineSHA256) || len(s.Interfaces) == 0 || len(s.Sources) == 0 || len(s.Targets) == 0 {
		return failure(2, "неверный lab-spec v1")
	}
	for _, v := range s.Interfaces {
		if !ifName.MatchString(v) || v == s.WANInterface || v == "lo" {
			return failure(2, "неверный lab ingress")
		}
	}
	for _, v := range s.Sources {
		q, e := netip.ParsePrefix(v)
		if e != nil || !q.Addr().Is4() || q.Masked().String() != v {
			return failure(2, "неверный managed source")
		}
	}
	for _, v := range s.Targets {
		q, e := netip.ParseAddr(v.IP)
		if e != nil || !q.Is4() || v.Port < 1 || v.Port > 65535 {
			return failure(2, "для W2 endpoint требуется IPv4/порт")
		}
		if v.Host != "" && (!canonicalHost(v.Host) || len(s.BootstrapDNS) == 0) {
			return failure(2, "неверный DNS bootstrap endpoint")
		}
	}
	if len(s.BootstrapDNS) > 4 {
		return failure(2, "слишком много lab bootstrap DNS")
	}
	for _, server := range s.BootstrapDNS {
		address, e := netip.ParseAddr(server)
		if e != nil || !address.Is4() || address.IsUnspecified() {
			return failure(2, "неверный bootstrap DNS IPv4")
		}
	}
	for name, sum := range s.Artifacts {
		if !safePath(name) || !hex256.MatchString(sum) {
			return failure(2, "неверный manifest lab")
		}
	}
	if s.Artifacts["bin/mihomo"] != s.EngineSHA256 || s.Artifacts["engine/mihomo.yaml"] == "" {
		return failure(2, "неполный lab manifest")
	}
	return nil
}
func safePath(p string) bool {
	return p != "" && !filepath.IsAbs(p) && filepath.Clean(p) == p && !strings.HasPrefix(p, "../") && !strings.Contains(p, "\\") && p != "."
}
func Prepare(o PrepareOptions) (Spec, error) {
	m, e := routing.ReadModel(o.Model)
	if e != nil {
		return Spec{}, e
	}
	p, e := routing.Load(m, o.Lists)
	if e != nil {
		return Spec{}, e
	}
	credentials, e := routing.ReadCredentials(m, o.Credentials)
	if e != nil {
		return Spec{}, e
	}
	_, files, e := routing.CompileLabBootstrap(p, credentials, o.LANIP, o.BootstrapGroup)
	if e != nil {
		return Spec{}, e
	}
	f, e := os.Open(o.Engine)
	if e != nil {
		return Spec{}, failure(4, "не найден бинарник mihomo")
	}
	info, se := f.Stat()
	if se != nil || !info.Mode().IsRegular() || info.Size() > 80<<20 {
		_ = f.Close()
		return Spec{}, failure(2, "неверный файл движка")
	}
	engine, e := io.ReadAll(io.LimitReader(f, (80<<20)+1))
	_ = f.Close()
	if e != nil || !hex256.MatchString(o.EngineSHA256) || digest(engine) != o.EngineSHA256 {
		return Spec{}, failure(2, "digest движка не совпадает")
	}
	token := make([]byte, 16)
	if _, e = rand.Read(token); e != nil {
		return Spec{}, e
	}
	s := Spec{Version: 1, Mode: "isolated-w2-lab", Token: hex.EncodeToString(token), WANInterface: o.WANInterface, ExpectedWANMAC: strings.ToLower(o.WANMAC), LANIP: o.LANIP, LANPrefix: o.LANPrefix, Interfaces: m.Settings.SourceInterfaces, Sources: m.Settings.ManagedSources, EngineSHA256: o.EngineSHA256, Artifacts: map[string]string{}, Targets: []Target{}}
	s.EngineVersion = o.EngineVersion
	usedAddresses := map[string]bool{}
	for _, ep := range m.Endpoints {
		target := Target{IP: ep.Server, Port: ep.Port}
		if address, e := netip.ParseAddr(ep.Server); e != nil || !address.Is4() {
			target.Host = strings.TrimSuffix(strings.ToLower(ep.Server), ".")
			target.IP = o.EndpointAddresses[ep.ID]
			usedAddresses[ep.ID] = true
			if target.IP == "" {
				return Spec{}, failure(2, "для DNS endpoint нужен --endpoint-address ID=IPv4")
			}
		}
		s.Targets = append(s.Targets, target)
	}
	for id := range o.EndpointAddresses {
		if !usedAddresses[id] {
			return Spec{}, failure(2, "лишний lab endpoint-address")
		}
	}
	if len(usedAddresses) > 0 {
		s.BootstrapDNS = append([]string(nil), m.Settings.DNS.Bootstrap...)
	}
	bundle := map[string][]byte{"bin/mihomo": engine}
	for name, b := range files {
		bundle["engine/"+name] = b
	}
	for name, b := range bundle {
		s.Artifacts[name] = digest(b)
	}
	if e = s.Validate(); e != nil {
		return Spec{}, e
	}
	bundle["lab-spec.json"] = pretty(s)
	if e = routing.WriteBundle(o.Output, bundle); e != nil {
		return Spec{}, e
	}
	if e = os.Chmod(filepath.Join(o.Output, "bin/mihomo"), 0700); e != nil {
		return Spec{}, e
	}
	return s, nil
}
func load(home string) (Spec, error) {
	var s Spec
	info, e := os.Lstat(home)
	if e != nil || !info.IsDir() || info.Mode().Perm()&0077 != 0 || !filepath.IsAbs(home) {
		return s, failure(2, "lab home должен быть отдельным абсолютным каталогом 0700")
	}
	b, e := routing.ReadInput(filepath.Join(home, "lab-spec.json"), 65536)
	if e != nil {
		return s, e
	}
	if e = routing.DecodeObject(b, &s); e != nil {
		return s, e
	}
	return s, s.Validate()
}
func verify(home string, s Spec) error {
	root, e := os.OpenRoot(home)
	if e != nil {
		return e
	}
	defer root.Close()
	for name, sum := range s.Artifacts {
		f, e := root.Open(name)
		if e != nil {
			return failure(4, "lab-артефакт недоступен")
		}
		st, e := f.Stat()
		if e != nil || !st.Mode().IsRegular() || st.Size() > 80<<20 {
			_ = f.Close()
			return failure(2, "неверный lab-артефакт")
		}
		h := sha256.New()
		_, e = io.Copy(h, io.LimitReader(f, (80<<20)+1))
		_ = f.Close()
		if e != nil || hex.EncodeToString(h.Sum(nil)) != sum {
			return failure(2, "lab-артефакт изменён после подготовки")
		}
	}
	return nil
}
func tag(s Spec) string {
	if s.Mode == "isolated-w3-runtime" {
		return "warren-core-w3:" + s.Token
	}
	return "warren-core-w2:" + s.Token
}
func statePath(home string) string { return filepath.Join(home, "state.json") }
func checkRoot() error {
	if os.Geteuid() != 0 {
		return failure(2, "lab runtime требует root на тестовом OpenWrt")
	}
	return nil
}
func describe(s Spec) map[string]any {
	return map[string]any{"mode": s.Mode, "token": s.Token, "interfaces": s.Interfaces, "sources": s.Sources, "lan_ip": s.LANIP, "routing_table": RouteTable, "mark": Mark, "cold_boot_guarantee": false}
}
