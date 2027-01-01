package remote

import (
	"bytes"
	"encoding/json"
	"net/netip"
	"os"
	"path/filepath"
	"slices"
	"syscall"
	"time"

	"warren/core/lab"
	"warren/core/routing"
	"warren/core/state"
)

const hopHelper = "8f1ac2b2af21e2fd3d954521ab0367d57ae97222e7d763db3cdf2b49a668163a"
const hopUnit = "55d2eb87663119d48b39def63ad541f3984391240c3992f01ae14dd71ee15171"

var errHopSSH = &routing.Error{Code: 4, Message: "Нет подтверждения SSH от VPS. Проверьте доступ и повторите незавершённый шаг."}
var errRole = &routing.Error{Code: 3, Message: "Входы на мосте и выходе не подтверждают запрошенную роль."}
var errService = &routing.Error{Code: 4, Message: "Выделенная служба Hop не подтвердила запуск или остановку."}

type hopPlan struct {
	Invited                                                                          bool       `json:",omitempty"`
	Client                                                                           string     `json:",omitempty"`
	Host                                                                             string     `json:",omitempty"`
	ClientSource                                                                     string     `json:",omitempty"`
	SNI                                                                              string     `json:",omitempty"`
	Parent                                                                           string     `json:",omitempty"`
	Root                                                                             string     `json:",omitempty"`
	Original                                                                         string     `json:",omitempty"`
	Sealed                                                                           bool       `json:",omitempty"`
	EntryGone                                                                        bool       `json:",omitempty"`
	ExitGone                                                                         bool       `json:",omitempty"`
	Paths                                                                            *PathOrder `json:",omitempty"`
	OriginM, OriginE                                                                 hopOrigin
	ID, Owner, Phase, Source, EntryIP, ExitIP, EntryBinding, ExitBinding, Assignment string
	Base, Candidate, Generation, Restored, Country                                   string
	Sequence                                                                         uint64
	Created, Verified                                                                int64
	Port                                                                             int
	Persistent                                                                       bool
	Roles                                                                            [2]hopRole
	Reverse                                                                          *hopRole `json:",omitempty"`
}

type HopReport struct {
	Current    bool        `json:"current,omitempty"`
	Activated  bool        `json:"activated,omitempty"`
	SNI        string      `json:"sni,omitempty"`
	Parent     string      `json:"parent,omitempty"`
	Sealed     bool        `json:"sealed,omitempty"`
	EntryGone  bool        `json:"entry_removed,omitempty"`
	ExitGone   bool        `json:"exit_removed,omitempty"`
	Paths      *PathOrder  `json:"paths,omitempty"`
	Health     *PairHealth `json:"health,omitempty"`
	ID         string      `json:"operation_id"`
	State      string      `json:"state"`
	Group      string      `json:"group"`
	Endpoint   string      `json:"endpoint"`
	Entry      string      `json:"entry_node_id"`
	Exit       string      `json:"exit_node_id"`
	Port       int         `json:"port"`
	Country    string      `json:"country,omitempty"`
	Verified   int64       `json:"verified_at,omitempty"`
	Persistent bool        `json:"persistent"`
	Reverse    string      `json:"reverse_endpoint,omitempty"`
	Selected   string      `json:"selected,omitempty"`
}
type hopObservation struct {
	Enabled      *bool  `json:"enabled"`
	Error        string `json:"error"`
	State        string `json:"state"`
	Caller       string `json:"caller"`
	Ports        []int  `json:"ports"`
	ReverseLinks []int  `json:"reverse_links"`
}
type hopController struct {
	home string
	m, e transport
	p    hopPlan
}

func (h *hopController) save(phase string) error {
	p := &h.p
	p.Phase = phase
	data, err := json.Marshal(p)
	if err != nil {
		return errStore
	}
	return (&manager{home: h.home}).store(p.filename(), data)
}
func (h *hopController) load(id string) error {
	data, e := read(filepath.Join(h.home, "hop-"+id+".json"), 64<<10)
	p := &h.p
	if e != nil || json.Unmarshal(data, p) != nil {
		return errStore
	}
	canonical, _ := json.Marshal(p)
	if !bytes.Equal(data, canonical) || p.ID != id || !idPattern.MatchString(p.Owner) || !p.Paths.valid() || (p.Paths != nil && p.Reverse == nil) || !p.validRotation() || !p.matchesAssignment() || p.EntryBinding != h.m.binding || p.ExitBinding != h.e.binding || p.EntryIP != h.m.dst.Address || p.ExitIP != h.e.dst.Address {
		return errStale
	}
	return nil
}
func (h *hopController) node(entry bool, op string) (hopObservation, error) {
	p := &h.p
	s, peer := &h.e, p.EntryIP
	if entry {
		s, peer = &h.m, p.Source
	}
	fresh := transport{home: s.home}
	if err := fresh.load(); err != nil || fresh.binding != s.binding {
		return hopObservation{}, errStale
	}
	helper, err := pinned(s.home, "warren-hop.py", hopHelper, 64<<10)
	if err != nil {
		return hopObservation{}, err
	}
	unit, err := pinned(s.home, "warren-hop.service", hopUnit, 4096)
	if err != nil {
		return hopObservation{}, err
	}
	var archive []byte
	if op == "start" {
		archive, err = pinned(h.home, "xray.zip", archives["x86_64"], 64<<20)
		if err != nil {
			return hopObservation{}, err
		}
	}
	req := obj{"op": op, "id": p.ID, "owner": p.Owner, "port": p.Port, "persistent": p.Persistent, "address": s.dst.Address, "entry": entry, "peer": peer, "config": p.config(entry, s.dst.Address, p.ExitIP), "unit": unit}
	if p.Reverse != nil {
		req["reverse"] = true
		req["partner"] = p.EntryIP
		if entry {
			req["partner"] = p.ExitIP
		}
	}
	header, _ := json.Marshal(req)
	data, err := s.exchange(helper, header, archive)
	if err == errSSH && op != "health" {
		return hopObservation{}, errHopSSH
	}
	if err != nil {
		return hopObservation{}, err
	}
	var r hopObservation
	if json.Unmarshal(data, &r) != nil {
		return r, errSSH
	}
	switch r.Error {
	case "":
	case "service":
		return r, errService
	case "artifact":
		return r, errArtifact
	case "port", "conflict", "resources", "version":
		return r, errConflict
	default:
		return r, errHost
	}
	a, e := netip.ParseAddr(r.Caller)
	if e != nil || !a.Is4() || !a.IsGlobalUnicast() {
		return r, errSSH
	}
	expected := "running"
	if op == "inspect" || op == "stop" {
		expected = "absent"
	}
	if op == "pause" || (op == "health" && r.State == "stopped") {
		expected = "stopped"
	}
	if p.Persistent && expected != "absent" {
		if r.Enabled == nil || op != "health" && *r.Enabled != (expected == "running") {
			return r, errService
		}
	}
	if r.State != expected {
		return r, errService
	}
	return r, nil
}
func (h *hopController) prepare(port int, persistent, reverse bool, paths *PathOrder) error {
	return h.preparePair(port, persistent, reverse, paths, nil, "")
}
func (h *hopController) preparePair(port int, persistent, reverse bool, paths *PathOrder, old *hopPlan, name string) error {
	if !paths.valid() || paths != nil && reverse {
		return errTarget
	}
	reverse = reverse || paths != nil
	if port < 1024 || port > 65533 || reverse && port > 65531 {
		return errTarget
	}
	if _, e := pinned(h.home, "xray.zip", archives["x86_64"], 64<<20); e != nil {
		return e
	}
	base, e := lab.HopRecord()
	if e != nil {
		return e
	}
	p := &h.p
	*p = hopPlan{Paths: paths, ID: randomID(), Owner: randomID(), Created: time.Now().Unix(), EntryIP: h.m.dst.Address, ExitIP: h.e.dst.Address, EntryBinding: h.m.binding, ExitBinding: h.e.binding, Port: port, Persistent: persistent, Base: base.Active, Sequence: base.Sequence}
	if old != nil {
		if !old.mayRotate(base, port, name) {
			return errStale
		}
		p.Parent = old.ID
		p.Root = old.routeID()
		p.Original = old.baseline()
		p.SNI = name
	}
	if p.OriginM, e = originFor(p.serverName()); e != nil {
		return e
	}
	if p.OriginE, e = originFor(p.serverName()); e != nil {
		return e
	}
	for i := range p.Roles {
		if p.Roles[i].Client, e = newCredential(); e != nil {
			return e
		}
		if p.Roles[i].Link, e = newCredential(); e != nil {
			return e
		}
	}
	if reverse {
		p.Reverse = &hopRole{}
		if p.Reverse.Client, e = newCredential(); e != nil {
			return e
		}
		if p.Reverse.Link, e = newCredential(); e != nil {
			return e
		}
	}
	p.Candidate, e = lab.HopCandidate(base, p.routes(), nil)
	if e != nil {
		return e
	}
	v, e := h.node(true, "inspect")
	if e != nil {
		return e
	}
	p.Source = v.Caller
	if _, e = h.node(false, "inspect"); e != nil {
		return e
	}
	p.Assignment = p.assignment()
	return h.save("prepared")
}

func (h *hopController) publish() error {
	p := &h.p
	if p.Phase == "published" || p.Phase == "verified" {
		return nil
	}
	if p.Phase != "prepared" && p.Phase != "receiver" && p.Phase != "sender" {
		return errStale
	}
	age := time.Now().Unix() - p.Created
	if age < 0 || age > 600 {
		return errStale
	}
	if e := p.current(); e != nil {
		return e
	}
	if p.Phase == "prepared" {
		if e := h.save("receiver"); e != nil {
			return e
		}
	}
	// Prepare the listener before the initiator. In hot mode the
	// ordinary M -> E sender stays idle until a client probe.
	firstEntry := p.Reverse != nil
	if p.Phase == "receiver" {
		if _, e := h.node(firstEntry, "start"); e != nil {
			return e
		}
		if e := h.save("sender"); e != nil {
			return e
		}
	}
	if _, e := h.node(firstEntry, "verify"); e != nil {
		return e
	}
	if _, e := h.node(!firstEntry, "start"); e != nil {
		return e
	}
	if firstEntry {
		if err := h.waitRegistration(); err != nil {
			return err
		}
	}
	return h.save("published")
}

func (p *hopPlan) current() error {
	base := state.Record{Active: p.Base, Sequence: p.Sequence}
	candidate, e := lab.HopCandidate(base, p.routes(), nil)
	if e != nil || candidate != p.Candidate {
		return errStale
	}
	return nil
}

// The entry must see only the role being tested. At the exit Xray can
// retain the previous role's UDP association after the entry probe exits.
// Require the requested port on both hosts and allow only its sibling on E.
func checkRole(base, role int, m, e hopObservation) error {
	port := base + role
	if (role != 0 && role != 1) || m.State != "running" || e.State != "running" ||
		!slices.Equal(m.Ports, []int{port}) ||
		(!slices.Equal(e.Ports, []int{port}) && !slices.Equal(e.Ports, []int{base, base + 1})) {
		return errRole
	}
	return nil
}
func (h *hopController) witness(i int) error {
	m, e, err := h.observe()
	if err != nil {
		return err
	}
	if h.p.Reverse != nil {
		if i == 1 {
			return checkRole(h.p.Port, i, m, e)
		}
		return reverseProof(h.p.Port, i == 3, false, m, e)
	}
	return checkRole(h.p.Port, i, m, e)
}
func (h *hopController) check() error {
	p := &h.p
	if p.Phase != "published" && p.Phase != "verified" {
		return errStale
	}
	if e := p.current(); e != nil {
		return e
	}
	cc := ""
	order := []int{1, 0}
	if p.Reverse != nil {
		order = []int{1, 3, 0}
	}
	// Bound the age of the first observation as well as the last.
	started := time.Now().Unix()
	if p.Paths != nil {
		country, err := h.checkPaths()
		if err != nil {
			return err
		}
		cc = country
		order = nil
	}
	for _, i := range order {
		link := p.routes().ReturnLink
		if i != 3 {
			link = p.link(i)
		}
		country, e := lab.HopProbe(link, p.ExitIP, func() error { return h.witness(i) })
		if e != nil {
			return e
		}
		if cc != "" && cc != country {
			return errRole
		}
		cc = country
	}
	p.Country = cc
	p.Verified = started
	if !p.fresh() {
		return errStale
	}
	return h.save("verified")
}

func (h *hopController) activate() error {
	p := &h.p
	if p.Phase == "active" {
		return h.live()
	}
	if p.Phase == "published" || p.Phase == "verified" {
		if err := h.check(); err != nil {
			return err
		}
		if !p.fresh() {
			return errStale
		}
		_, e := lab.HopCandidate(state.Record{Active: p.Base, Sequence: p.Sequence}, p.routes(), func(id string) error {
			p.Generation = id
			return h.save("activating")
		})
		if e != nil {
			return e
		}
	}
	if p.Phase != "activating" {
		return errStale
	}
	r, e := lab.HopRecord()
	if e != nil || r.Desired != p.Generation {
		return errStale
	}
	if r.Active != p.Generation {
		if r.Active != p.Base || !p.fresh() {
			return errStale
		}
		if e = lab.HopApply(p.Generation); e != nil {
			if undo := h.rollback(); undo != nil {
				return undo
			}
			return e
		}
	}
	if e = h.live(); e != nil {
		if undo := h.rollback(); undo != nil {
			return undo
		}
		return e
	}
	return h.save("active")
}
func (p *hopPlan) fresh() bool {
	age := time.Now().Unix() - p.Verified
	return age >= 0 && age <= 30
}
func (h *hopController) live() error {
	r, e := lab.HopRecord()
	if e != nil || r.Active != h.p.Generation || r.Desired != r.Active {
		return errStale
	}
	if h.p.Reverse != nil {
		return h.liveHot()
	}
	return lab.HopLive(h.p.ExitIP, func() error { return h.witness(0) })
}

func (h *hopController) rollback() error {
	p := &h.p
	if p.Phase == "restored" || p.Phase == "removed" {
		return nil
	}
	switch p.Phase {
	case "active", "activating", "restoring", "revoked":
	case "pausing", "paused", "resuming", "recovering":
		if p.Generation == "" {
			return errStale
		}
	default:
		return errStale
	}
	r, e := lab.HopRecord()
	if e != nil {
		return e
	}
	if r.Active == p.baseline() && r.Desired == p.baseline() {
		return h.save("restored")
	}
	if r.Desired == p.Generation {
		_, e = lab.HopStagePrevious(p.baseline(), p.Generation, func(id string) error {
			p.Restored = id
			return h.save("restoring")
		})
		if e != nil {
			return e
		}
	} else if p.Phase != "restoring" || r.Desired != p.Restored {
		return errStale
	}
	if e = lab.HopApply(p.Restored); e != nil {
		return e
	}
	if p.Parent != "" && !p.Sealed {
		if err := h.restoreParent(); err != nil {
			return err
		}
	}
	return h.save("restored")
}

func (h *hopController) remove() error {
	p := &h.p
	switch p.Phase {
	case "removed":
		return nil
	case "prepared":
		return h.save("removed")
	case "pausing", "paused", "resuming", "recovering":
		if p.Generation != "" {
			return errStale
		}
	case "receiver", "sender", "published", "verified", "restored", "removing", "revoked":
	default:
		return errStale
	}
	r, e := lab.HopRecord()
	if e != nil || r.Active != r.Desired || r.Active == p.Generation {
		return errStale
	}
	if p.Restored != "" && (p.Parent == "" || p.Sealed) {
		if e = lab.HopRetire(p.Restored, p.Generation, p.baseline()); e != nil {
			return e
		}
	}
	if e = lab.HopUnused(p.EntryIP, p.Port); e != nil {
		return e
	}
	if e = h.save("removing"); e != nil {
		return e
	}
	return h.stopBoth("removed")
}

func RunHop(home, action, id string, port int, persistent, reverse bool, paths *PathOrder) (HopReport, error) {
	return RunMaintenance(home, action, id, port, persistent, reverse, paths, "")
}
func RunMaintenance(home, action, id string, port int, persistent, reverse bool, paths *PathOrder, name string) (HopReport, error) {
	var out HopReport
	if name != "" && action != "rotate" {
		return out, errTarget
	}
	if action != "prepare" && !idPattern.MatchString(id) {
		return out, errTarget
	}
	var locks []*os.File
	defer func() {
		for _, f := range locks {
			f.Close()
		}
	}()
	for _, dir := range []string{home, filepath.Join(home, "entry"), filepath.Join(home, "exit")} {
		real, e := filepath.EvalSymlinks(dir)
		if e != nil || real != dir || !filepath.IsAbs(dir) || !private(dir, true) {
			return out, errStore
		}
		f, e := os.Open(dir)
		if e != nil {
			return out, errStore
		}
		locks = append(locks, f)
		if syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB) != nil {
			return out, errStale
		}
	}
	h := hopController{home: home, m: transport{home: filepath.Join(home, "entry")}, e: transport{home: filepath.Join(home, "exit")}}
	for _, s := range []*transport{&h.m, &h.e} {
		if e := s.load(); e != nil {
			return out, e
		}
		if !s.dst.Managed {
			return out, errConflict
		}
	}
	if h.m.dst.Node == h.e.dst.Node || h.m.dst.Address == h.e.dst.Address || h.m.dst.Pin == h.e.dst.Pin {
		return out, errConflict
	}
	if action != "prepare" {
		if e := h.load(id); e != nil {
			return out, e
		}
	}
	var err error
	switch action {
	case "prepare":
		err = h.prepare(port, persistent, reverse, paths)
	case "forget":
		if h.p.Phase != "removed" {
			return out, errStale
		}
		// Keep the public receipt but erase all private role material.
		if e := os.Remove(filepath.Join(home, "hop-"+id+".json")); e != nil {
			return out, errStore
		}
		return HopReport{ID: id, State: "forgotten"}, nil
	case "rotate":
		old := h.p
		if name == "" {
			name = old.serverName()
		}
		err = h.preparePair(port, true, old.Reverse != nil && old.Paths == nil, old.Paths, &old, name)
	case "finalize":
		err = h.finalize()
	case "revoke":
		err = h.revoke()
	case "publish":
		err = h.publish()
	case "check":
		err = h.check()
	case "activate":
		err = h.activate()
	case "verify":
		err = h.live()
	case "rollback":
		err = h.rollback()
	case "remove":
		err = h.remove()
	case "health":
		if !h.p.Persistent {
			return out, errStale
		}
	case "pause", "resume", "recover":
		err = h.maintenance(action)
	case "status":
	default:
		return out, errTarget
	}
	if err != nil {
		return out, err
	}
	p := h.p
	out = HopReport{SNI: p.serverName(), Parent: p.Parent, Sealed: p.Sealed, EntryGone: p.EntryGone, ExitGone: p.ExitGone, Paths: p.Paths, ID: p.ID, State: p.Phase, Group: "general", Endpoint: p.endpoint(), Entry: h.m.dst.Node, Exit: h.e.dst.Node, Port: p.Port, Country: p.Country, Verified: p.Verified, Persistent: p.Persistent}
	out.Activated = p.Generation != ""
	if out.Activated {
		rec, e := lab.HopRecord()
		out.Current = e == nil && rec.Active == p.Generation && rec.Desired == p.Generation
	}
	if action == "health" {
		health := h.health()
		out.Health = &health
	}
	if p.Reverse != nil {
		out.Reverse = p.routes().Reverse
		if p.Phase == "active" {
			out.Selected, _ = lab.HopSelected(p.Generation, p.routes())
		}
	}
	return out, nil
}
