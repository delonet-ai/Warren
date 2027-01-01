package lab

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"

	"warren/core/routing"
)

type Runner interface {
	Run(context.Context, []string, []byte) ([]byte, error)
}
type Native struct{}

func (Native) Run(ctx context.Context, args []string, input []byte) ([]byte, error) {
	cmd := exec.CommandContext(ctx, args[0], args[1:]...)
	if input != nil {
		cmd.Stdin = strings.NewReader(string(input))
	}
	return cmd.CombinedOutput()
}

type State struct {
	Token     string `json:"token"`
	Phase     string `json:"phase"`
	UpdatedAt string `json:"updated_at"`
}
type Status struct {
	Mode              string `json:"mode"`
	EngineBuild       string `json:"engine_build"`
	Phase             string `json:"phase"`
	EngineReady       bool   `json:"engine_ready"`
	Interception      bool   `json:"interception"`
	ColdBootGuarantee bool   `json:"cold_boot_guarantee"`
}
type Controller struct {
	home            string
	spec            Spec
	runner          Runner
	inspect         func(Spec) error
	inspectRecovery func(Spec) error
	mu              sync.Mutex
	ready           func() bool
	lookup          func(context.Context, string, string) ([]netip.Addr, error)
}

func newController(home string, r Runner, inspect func(Spec) error, recovery ...func(Spec) error) (*Controller, error) {
	s, e := load(home)
	if e != nil {
		return nil, e
	}
	c := &Controller{home: home, spec: s, runner: r, inspect: inspect, inspectRecovery: inspect}
	if len(recovery) > 0 {
		c.inspectRecovery = recovery[0]
	}
	return c, nil
}
func inspectDevice(s Spec) error {
	if e := checkRoot(); e != nil {
		return e
	}
	b, e := os.ReadFile("/etc/openwrt_release")
	if e != nil || !strings.Contains(string(b), "OpenWrt") {
		return failure(2, "lab apply поддержан только на тестовом OpenWrt")
	}
	b, e = os.ReadFile(filepath.Join("/sys/class/net", s.WANInterface, "address"))
	if e != nil || strings.ToLower(strings.TrimSpace(string(b))) != s.ExpectedWANMAC {
		return failure(3, "WAN MAC не совпадает с выбранным тестовым устройством")
	}
	return nil
}
func inspectNative(s Spec) error {
	if e := inspectDevice(s); e != nil {
		return e
	}
	found := false
	for _, name := range s.Interfaces {
		iface, e := net.InterfaceByName(name)
		if e != nil || iface.Flags&net.FlagUp == 0 {
			return failure(3, "lab ingress недоступен")
		}
		addresses, e := iface.Addrs()
		if e != nil {
			return e
		}
		for _, addr := range addresses {
			if prefix, err := netip.ParsePrefix(addr.String()); err == nil && prefix.Addr().String() == s.LANIP {
				if prefix.Masked().String() != s.LANPrefix {
					return failure(3, "LAN-префикс не совпадает с фактической сетью интерфейса")
				}
				found = true
			}
		}
	}
	if !found {
		return failure(3, "LAN control IP отсутствует на ingress")
	}
	return nil
}
func (c *Controller) run(args []string, input []byte) ([]byte, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 12*time.Second)
	defer cancel()
	return c.runner.Run(ctx, args, input)
}
func (c *Controller) command(args ...string) error {
	if _, e := c.run(args, nil); e != nil {
		return failure(4, "не выполнена команда "+filepath.Base(args[0]))
	}
	return nil
}
func (c *Controller) nft(batch string) error {
	if _, e := c.run([]string{"nft", "-c", "-f", "-"}, []byte(batch)); e != nil {
		return failure(4, "nft отверг подготовленные правила")
	}
	if _, e := c.run([]string{"nft", "-f", "-"}, []byte(batch)); e != nil {
		return failure(4, "не удалось применить nft batch")
	}
	return nil
}
func (c *Controller) readState() (State, error) {
	b, e := routing.ReadInput(statePath(c.home), 4096)
	if e != nil {
		if _, se := os.Stat(statePath(c.home)); os.IsNotExist(se) {
			return State{Token: c.spec.Token, Phase: "prepared"}, nil
		}
		return State{}, e
	}
	var s State
	if e = routing.DecodeObject(b, &s); e != nil {
		return s, e
	}
	if s.Token != c.spec.Token {
		return s, failure(3, "lab journal принадлежит другому стенду")
	}
	return s, nil
}
func (c *Controller) state(phase string) error {
	state := State{c.spec.Token, phase, time.Now().UTC().Format(time.RFC3339)}
	tmp, e := os.CreateTemp(c.home, "state-*.tmp")
	if e != nil {
		return e
	}
	name := tmp.Name()
	defer os.Remove(name)
	if e = tmp.Chmod(0600); e == nil {
		_, e = tmp.Write(pretty(state))
	}
	if e == nil {
		e = tmp.Sync()
	}
	ce := tmp.Close()
	if e != nil {
		return e
	}
	if ce != nil {
		return ce
	}
	if e = os.Rename(name, statePath(c.home)); e != nil {
		return e
	}
	f, e := os.Open(c.home)
	if e != nil {
		return e
	}
	defer f.Close()
	return f.Sync()
}
func (c *Controller) locked(fn func() error) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	f, e := os.OpenFile(filepath.Join(c.home, "operation.lock"), os.O_CREATE|os.O_RDWR, 0600)
	if e != nil {
		return e
	}
	defer f.Close()
	if e = syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); e != nil {
		return failure(3, "другая lab-операция уже выполняется")
	}
	defer syscall.Flock(int(f.Fd()), syscall.LOCK_UN)
	return fn()
}
func (c *Controller) owned() (bool, error) {
	return c.ownedTable(Table)
}
func (c *Controller) ownedTable(name string) (bool, error) {
	b, e := c.run([]string{"nft", "-j", "list", "tables"}, nil)
	if e != nil {
		return false, failure(4, "не удалось прочитать nft inventory")
	}
	var doc struct {
		NFTables []map[string]json.RawMessage `json:"nftables"`
	}
	if e = json.Unmarshal(b, &doc); e != nil {
		return false, failure(4, "неверный nft inventory")
	}
	exists := false
	for _, entry := range doc.NFTables {
		var table struct{ Family, Name string }
		if raw, ok := entry["table"]; ok {
			_ = json.Unmarshal(raw, &table)
			if table.Family == "inet" && table.Name == name {
				exists = true
			}
		}
	}
	if !exists {
		return false, nil
	}
	b, e = c.run([]string{"nft", "-j", "list", "table", "inet", name}, nil)
	if e != nil {
		return false, failure(4, "не удалось прочитать guard")
	}
	doc.NFTables = nil
	if e = json.Unmarshal(b, &doc); e != nil {
		return false, e
	}
	for _, entry := range doc.NFTables {
		var table struct{ Name, Comment string }
		if raw, ok := entry["table"]; ok {
			_ = json.Unmarshal(raw, &table)
			if table.Name == name && table.Comment == tag(c.spec) {
				return true, nil
			}
		}
	}
	return false, failure(3, "nft-ресурс занят другим владельцем")
}
func (c *Controller) preflight() error {
	if e := cInspect(c); e != nil {
		return e
	}
	if e := verify(c.home, c.spec); e != nil {
		return e
	}
	if e := c.checkBootstrap(); e != nil {
		return e
	}
	for _, key := range []string{"flow_offloading", "flow_offloading_hw"} {
		b, _ := c.run([]string{"uci", "-q", "get", "firewall.@defaults[0]." + key}, nil)
		if strings.TrimSpace(string(b)) == "1" {
			return failure(3, "на изолированном стенде должен быть отключён flow offload")
		}
	}
	b, e := c.run([]string{"nft", "-j", "list", "tables"}, nil)
	if e != nil {
		return e
	}
	if strings.Contains(string(b), "PodkopTable") {
		return failure(3, "обнаружен другой глобальный interceptor")
	}
	b, e = c.run([]string{"ip", "-j", "-4", "rule", "show"}, nil)
	if e != nil {
		return e
	}
	var rules []map[string]any
	if e = json.Unmarshal(b, &rules); e != nil {
		return e
	}
	for _, r := range rules {
		if fmt.Sprint(r["priority"]) == Priority {
			return failure(3, "приоритет policy rule уже занят")
		}
	}
	b, e = c.run([]string{"ip", "-j", "-4", "route", "show", "table", "all"}, nil)
	if e != nil {
		return e
	}
	var routes []map[string]any
	if e = json.Unmarshal(b, &routes); e != nil {
		return e
	}
	for _, r := range routes {
		if fmt.Sprint(r["table"]) == RouteTable {
			return failure(3, "routing table уже занята")
		}
	}
	b, e = c.run([]string{filepath.Join(c.home, "bin/mihomo"), "-v"}, nil)
	if e != nil || !strings.Contains(string(b), " "+c.spec.engineVersion()+" ") {
		return failure(2, "версия mihomo не совпадает с pinned контрактом")
	}
	b, e = c.run([]string{filepath.Join(c.home, "bin/mihomo"), "-t", "-d", filepath.Join(c.home, "engine"), "-f", filepath.Join(c.home, "engine/mihomo.yaml")}, nil)
	if e != nil {
		_ = os.WriteFile(filepath.Join(c.home, "syntax-error.log"), b, 0600)
		return failure(2, "mihomo syntax check завершился ошибкой; private log сохранён")
	}
	return nil
}
func cInspect(c *Controller) error {
	if c.inspect == nil {
		return nil
	}
	return c.inspect(c.spec)
}
func (c *Controller) engineReady() bool {
	if c.ready != nil {
		return c.ready()
	}
	return controllerReady(filepath.Join(c.home, "engine"), c.spec.engineVersion())
}
func controllerReady(home, expected string) bool {
	b, code, e := unixRequestTimeout(filepath.Join(home, "run/controller.sock"), "GET", "/version", time.Second)
	return e == nil && code == http.StatusOK && engineVersionMatches(b, expected)
}
func engineVersionMatches(b []byte, expected string) bool {
	var version struct {
		Meta    bool   `json:"meta"`
		Version string `json:"version"`
	}
	return routing.DecodeObject(b, &version) == nil && version.Meta && version.Version == expected
}
func (c *Controller) Status() (Status, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	s, e := c.readState()
	if e != nil {
		return Status{}, e
	}
	owned, e := c.owned()
	if e != nil {
		return Status{}, e
	}
	return Status{Mode: "isolated-w2-lab", EngineBuild: c.spec.engineVersion(), Phase: s.Phase, EngineReady: c.engineReady(), Interception: owned && (s.Phase == "active"), ColdBootGuarantee: false}, nil
}
func (c *Controller) Apply() error {
	return c.locked(func() error {
		s, e := c.readState()
		if e != nil {
			return e
		}
		owned, e := c.owned()
		if e != nil {
			return e
		}
		if owned {
			if e = cInspect(c); e != nil {
				return e
			}
			if e = verify(c.home, c.spec); e != nil {
				return e
			}
			if s.Phase == "active" {
				if !c.engineReady() {
					return failure(4, "guard сохранён, движок не готов")
				}
				return nil
			}
			return failure(3, "нужен явный recover незавершённого lab apply")
		}
		if e = c.preflight(); e != nil {
			return e
		}
		if !c.engineReady() {
			return failure(4, "controller mihomo ещё не готов")
		}
		if e = c.state("preparing"); e != nil {
			return e
		}
		if e = c.nft(rules(c.spec, false, false)); e != nil {
			return e
		}
		if e = c.state("guarded"); e != nil {
			return e
		}
		if e = c.command("ip", "-4", "route", "add", "local", "0.0.0.0/0", "dev", "lo", "table", RouteTable, "proto", Proto); e != nil {
			return e
		}
		if e = c.command("ip", "-4", "rule", "add", "priority", Priority, "fwmark", Mark+"/"+Mark, "lookup", RouteTable); e != nil {
			return e
		}
		if e = c.nft(rules(c.spec, true, true)); e != nil {
			return e
		}
		if !c.engineReady() {
			_ = c.state("failed_guarded")
			return failure(5, "движок потерял готовность; guard оставлен")
		}
		return c.state("active")
	})
}
func (c *Controller) Recover() error {
	return c.locked(func() error {
		if c.inspectRecovery != nil {
			if e := c.inspectRecovery(c.spec); e != nil {
				return e
			}
		}
		s, e := c.readState()
		if e != nil {
			return e
		}
		owned, e := c.owned()
		if e != nil {
			return e
		}
		if !owned && (s.Phase == "prepared" || s.Phase == "recovered") {
			return c.state("recovered")
		}
		if e = c.state("recovering"); e != nil {
			return e
		}
		if owned {
			if e = c.nft(rules(c.spec, false, true)); e != nil {
				return e
			}
		}
		// Delete only the exact tuple owned by this controller. "not present" is
		// acceptable; verify that no foreign rule/table gets flushed.
		b, e := c.run([]string{"ip", "-j", "-4", "rule", "show"}, nil)
		if e != nil {
			return e
		}
		var rr []map[string]any
		if e = json.Unmarshal(b, &rr); e != nil {
			return e
		}
		for _, r := range rr {
			if fmt.Sprint(r["priority"]) == Priority {
				if fmt.Sprint(r["table"]) != RouteTable {
					return failure(3, "policy rule drift; guard сохранён")
				}
				if e = c.command("ip", "-4", "rule", "del", "priority", Priority, "fwmark", Mark+"/"+Mark, "lookup", RouteTable); e != nil {
					return e
				}
			}
		}
		b, e = c.run([]string{"ip", "-j", "-4", "route", "show", "table", "all"}, nil)
		if e != nil {
			return e
		}
		var routes []map[string]any
		if e = json.Unmarshal(b, &routes); e != nil {
			return e
		}
		for _, r := range routes {
			if fmt.Sprint(r["table"]) == RouteTable {
				if r["dev"] != "lo" || r["type"] != "local" {
					return failure(3, "routing table drift; guard сохранён")
				}
				if e = c.command("ip", "-4", "route", "del", "local", "0.0.0.0/0", "dev", "lo", "table", RouteTable, "proto", Proto); e != nil {
					return e
				}
			}
		}
		if owned {
			if e = c.nft("delete table inet " + Table + "\n"); e != nil {
				return e
			}
		}
		return c.state("recovered")
	})
}
func (c *Controller) Fault(enable bool) error {
	return c.locked(func() error {
		owned, e := c.owned()
		if e != nil {
			return e
		}
		if !owned {
			return failure(3, "lab ещё не активен")
		}
		if enable {
			return c.nft(faultRules(c.spec))
		}
		return c.nft("flush chain inet " + Table + " endpoint_fault\ndelete chain inet " + Table + " endpoint_fault\n")
	})
}
func unixRequest(socket, method, path string) ([]byte, int, error) {
	return unixRequestTimeout(socket, method, path, 40*time.Second)
}
func unixRequestTimeout(socket, method, path string, timeout time.Duration) ([]byte, int, error) {
	return unixJSON(socket, method, path, nil, timeout)
}
func unixJSON(socket, method, path string, body io.Reader, timeout time.Duration) ([]byte, int, error) {
	return unixJSONLimit(socket, method, path, body, timeout, 65536)
}

func unixJSONLimit(socket, method, path string, body io.Reader, timeout time.Duration, maxResponse int64) ([]byte, int, error) {
	tr := &http.Transport{DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, "unix", socket)
	}}
	defer tr.CloseIdleConnections()
	client := &http.Client{Transport: tr, Timeout: timeout, CheckRedirect: func(*http.Request, []*http.Request) error {
		return http.ErrUseLastResponse
	}}
	req, e := http.NewRequest(method, "http://localhost"+path, body)
	if e != nil {
		return nil, 0, e
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	r, e := client.Do(req)
	if e != nil {
		return nil, 0, e
	}
	defer r.Body.Close()
	b, e := io.ReadAll(io.LimitReader(r.Body, maxResponse+1))
	if int64(len(b)) > maxResponse {
		return nil, r.StatusCode, failure(4, "слишком большой ответ контроллера")
	}
	return b, r.StatusCode, e
}
func (c *Controller) handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("/status", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "GET" {
			w.WriteHeader(405)
			return
		}
		s, e := c.Status()
		if e != nil {
			w.WriteHeader(409)
			_ = json.NewEncoder(w).Encode(map[string]any{"error": e.Error(), "code": routing.ExitCode(e)})
			return
		}
		_ = json.NewEncoder(w).Encode(s)
	})
	for path, action := range map[string]func() error{"/apply": c.Apply, "/recover": c.Recover, "/fault/on": func() error { return c.Fault(true) }, "/fault/off": func() error { return c.Fault(false) }} {
		mux.HandleFunc(path, func(w http.ResponseWriter, r *http.Request) {
			if r.Method != "POST" {
				w.WriteHeader(405)
				return
			}
			if e := action(); e != nil {
				w.WriteHeader(409)
				_ = json.NewEncoder(w).Encode(map[string]any{"error": e.Error(), "code": routing.ExitCode(e)})
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"result": "ok"})
		})
	}
	return mux
}
func Serve(ctx context.Context, home string) error {
	if e := checkRoot(); e != nil {
		return e
	}
	c, e := newController(home, Native{}, inspectNative, inspectDevice)
	if e != nil {
		return e
	}
	if e = inspectDevice(c.spec); e != nil {
		return e
	}
	if e = verify(home, c.spec); e != nil {
		return e
	}
	socket := filepath.Join(home, "core.sock")
	if _, _, e = unixRequest(socket, "GET", "/status"); e == nil {
		return failure(3, "lab controller уже запущен")
	}
	_ = os.Remove(socket)
	listener, e := net.Listen("unix", socket)
	if e != nil {
		return e
	}
	defer listener.Close()
	defer os.Remove(socket)
	if e = os.Chmod(socket, 0600); e != nil {
		return e
	}
	server := &http.Server{Handler: c.handler(), ReadHeaderTimeout: 3 * time.Second}
	go func() { <-ctx.Done(); _ = server.Close() }()
	e = server.Serve(listener)
	if e == http.ErrServerClosed {
		return nil
	}
	return e
}
func Request(home, action string) (any, error) {
	if e := checkRoot(); e != nil {
		return nil, e
	}
	method := "POST"
	if action == "status" {
		method = "GET"
	}
	b, status, e := unixRequest(filepath.Join(home, "core.sock"), method, "/"+action)
	if e != nil && action == "recover" {
		c, e := newController(home, Native{}, inspectNative, inspectDevice)
		if e != nil {
			return nil, e
		}
		if e = c.Recover(); e != nil {
			return nil, e
		}
		return map[string]any{"phase": "recovered", "protection_removed": true}, nil
	}
	if e != nil {
		return nil, failure(4, "lab controller недоступен")
	}
	return decodeResponse(b, status)
}
func decodeResponse(b []byte, status int) (any, error) {
	if status != 200 {
		var data struct {
			Error string `json:"error"`
			Code  int    `json:"code"`
		}
		_ = json.Unmarshal(b, &data)
		if data.Error == "" {
			data.Error = "lab операция отклонена"
		}
		if data.Code < 2 || data.Code > 5 {
			data.Code = 4
		}
		return nil, failure(data.Code, data.Error)
	}
	var out any
	e := json.Unmarshal(b, &out)
	return out, e
}
