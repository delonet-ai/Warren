package remote

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"
	"warren/core/directory"
	"warren/core/recovery"
)

var errCopy = errors.New("копия неполна или несовместима")
var errInUse = errors.New("на роутере уже есть профиль или данные другого владельца")
var errPair = errors.New("проверьте состояние пары, доступ SSH и архив Xray")
var errRevoked = errors.New("не удалось подтвердить актуальные права клиента")

var pairFile = regexp.MustCompile(`^(entry|exit)/(target[.]json|identity|[.]ssh/known_hosts|warren-recovery[.]py|warren-hop[.]py|warren-hop[.]service|warren-vps[.]py|warren-xray[.]service)$`)
var memberFile = regexp.MustCompile(`^(hop|client)-[0-9a-f]{32}[.]json$`)
var extras = []string{"awg/server.json", "amnezia-qos.tsv", "vivpn/account.json"}

type RouterImage struct {
	Reason             string   `json:",omitempty"`
	Partial            bool     `json:",omitempty"`
	Rights             []string `json:",omitempty"`
	Version            int
	Profile            json.RawMessage
	Modules            map[string][]byte
	Infra, InfraDigest string
}
type PairImage struct {
	Files map[string][]byte
}
type remoteImage struct {
	OK     bool   `json:"ok"`
	Config []byte `json:"config"`
	Unit   []byte `json:"unit"`
}

func fetchRuntime(h *hopController) (remoteImage, error) {
	var r remoteImage
	helper, e := pinned(h.e.home, "warren-recovery.py", recoveryHelper, 65536)
	if e != nil {
		return r, errArtifact
	}
	p := h.p
	cfg := p.config(true, p.EntryIP, p.ExitIP)
	header, _ := json.Marshal(obj{"op": "snapshot", "address": p.EntryIP, "id": p.ID, "owner": p.Owner, "before": cfg, "after": cfg})
	data, e := h.m.exchange(helper, header, nil)
	if e != nil {
		return r, e
	}
	if json.Unmarshal(data, &r) != nil || !r.OK || !bytes.Equal(cfg, r.Config) || len(r.Unit) == 0 || len(r.Unit) > 8192 {
		return remoteImage{}, errPair
	}
	return r, nil
}

type NetworkImage struct {
	Runtime map[string]remoteImage `json:",omitempty"`
	Version int
	Asset   string
	Pairs   map[string]PairImage
}
type Snapshot struct {
	Rights   []string `json:"rights,omitempty"`
	Name     string   `json:"name"`
	Infra    string   `json:"infra,omitempty"`
	Asset    string   `json:"asset,omitempty"`
	Created  int64    `json:"created"`
	Stamp    string   `json:"stamp,omitempty"`
	Pairs    int      `json:"pairs"`
	Clients  int      `json:"clients"`
	Verified int      `json:"verified"`
	Expected int      `json:"expected"`
	runtime  map[string]remoteImage
}

func eligibleNode(id string) bool {
	n := strings.ReplaceAll(strings.ToLower(id), "-", "")
	return nodeIDPattern.MatchString(id) && n != "de1" && n != "vpsde1"
}
func collectModules(root string) (map[string][]byte, error) {
	out := map[string][]byte{}
	for _, name := range extras {
		path := filepath.Join(root, name)
		if _, e := os.Lstat(path); os.IsNotExist(e) {
			continue
		}
		if !private(filepath.Dir(path), true) {
			return nil, errCopy
		}
		b, e := read(path, 1<<20)
		if e != nil {
			return nil, errCopy
		}
		out[name] = b
	}
	dir := filepath.Join(root, "enrollment")
	if _, e := os.Lstat(dir); !os.IsNotExist(e) {
		if !private(dir, true) {
			return nil, errCopy
		}
		for _, id := range directory.Saved(dir) {
			name := "enrollment/" + id + ".json"
			b, e := read(filepath.Join(root, name), 128<<10)
			if e != nil || !directory.ValidDevice(id, b) {
				return nil, errCopy
			}
			out[name] = b
		}
	}
	return out, nil
}

var nodeParts = []string{"target.json", "identity", ".ssh/known_hosts", "warren-hop.py", "warren-hop.service", "warren-vps.py", "warren-xray.service"}

func controllers(dir string) (*hopController, error) {
	h := &hopController{home: dir, m: transport{home: filepath.Join(dir, "entry")}, e: transport{home: filepath.Join(dir, "exit")}}
	for _, s := range []*transport{&h.m, &h.e} {
		if !private(s.home, true) || s.load() != nil || !s.dst.Managed || !eligibleNode(s.dst.Node) {
			return nil, errPair
		}
	}
	if h.m.dst.Address == h.e.dst.Address || h.m.dst.Pin == h.e.dst.Pin || h.m.dst.Node == h.e.dst.Node {
		return nil, errPair
	}
	return h, nil
}
func capturePair(home string, report *Snapshot, online bool) (PairImage, error) {
	im := PairImage{Files: map[string][]byte{}}
	h, e := controllers(home)
	if e != nil {
		return im, e
	}
	for _, side := range []string{"entry", "exit"} {
		for _, name := range nodeParts {
			rel := side + "/" + name
			data, e := read(filepath.Join(home, rel), 65536)
			if e != nil {
				return im, e
			}
			im.Files[rel] = data
		}
	}
	if b, e := pinned(h.e.home, "warren-recovery.py", recoveryHelper, 65536); e == nil {
		im.Files["exit/warren-recovery.py"] = b
	}
	files, e := os.ReadDir(home)
	if e != nil {
		return im, e
	}
	for _, f := range files {
		name := f.Name()
		if !memberFile.MatchString(name) {
			continue
		}
		raw, e := read(filepath.Join(home, name), 65536)
		if e != nil {
			return im, e
		}
		p, e := decodePlan(h, name, raw)
		if e != nil {
			return im, e
		}
		if !p.Persistent || p.Phase == "removed" {
			continue
		}
		if p.Phase == "active" {
			if p.Client != "" {
				report.Clients++
			}
			if online {
				h.p = p
				report.Expected++
				if runtime, e := fetchRuntime(h); e == nil {
					if report.runtime == nil {
						report.runtime = map[string]remoteImage{}
					}
					report.runtime[p.ID] = runtime
					report.Verified++
				}
			}
		}
		im.Files[name] = raw
	}
	return im, nil
}
func decodePlan(h *hopController, name string, raw []byte) (hopPlan, error) {
	var p hopPlan
	if json.Unmarshal(raw, &p) != nil {
		return p, errPair
	}
	canonical, _ := json.Marshal(p)
	if !bytes.Equal(canonical, raw) || !idPattern.MatchString(p.ID) || !idPattern.MatchString(p.Owner) || p.filename() != name || p.EntryBinding != h.m.binding || p.ExitBinding != h.e.binding || p.EntryIP != h.m.dst.Address || p.ExitIP != h.e.dst.Address || !p.Paths.valid() || !p.validRotation() || !p.matchesAssignment() {
		return p, errPair
	}
	return p, nil
}
func captureNetwork(v recovery.Vault, last Snapshot, online bool) (NetworkImage, Snapshot, error) {
	image := NetworkImage{Version: 1, Pairs: map[string]PairImage{}}
	var report Snapshot
	dirs, e := os.ReadDir(pairRoot)
	if os.IsNotExist(e) {
		return image, report, nil
	}
	if e != nil || !private(pairRoot, true) {
		return image, report, errPair
	}
	for _, d := range dirs {
		if !d.IsDir() || !eligibleNode(d.Name()) {
			continue
		}
		home := filepath.Join(pairRoot, d.Name())
		if !private(home, true) {
			return image, report, errPair
		}
		pair, e := capturePair(home, &report, online)
		if e != nil {
			return image, report, e
		}
		image.Pairs[d.Name()] = pair
		report.Pairs++
		if image.Asset == "" {
			if last.Asset != "" {
				if b, e := v.Read("asset", last.Asset); e == nil && digest(b) == archives["x86_64"] {
					image.Asset = last.Asset
				}
			}
			if image.Asset == "" {
				zip, e := pinned(home, "xray.zip", archives["x86_64"], 64<<20)
				if e != nil {
					return image, report, errPair
				}
				image.Asset, e = v.Save("asset", zip)
				if e != nil {
					return image, report, e
				}
			}
		}
	}
	image.Runtime = report.runtime
	report.Asset = image.Asset
	return image, report, nil
}
func commitSnapshot(v recovery.Vault, router RouterImage, net NetworkImage, report Snapshot) (Snapshot, error) {
	if len(net.Pairs) > 0 {
		names, err := v.List("rights")
		if err != nil {
			return Snapshot{}, err
		}
		if len(names) == 0 {
			initial, err := v.Save("rights", []byte("[]"))
			if err != nil {
				return Snapshot{}, err
			}
			names = []string{initial}
		}
		router.Rights = names
		report.Rights = names
		data, e := json.Marshal(net)
		if e != nil {
			return Snapshot{}, errCopy
		}
		router.Infra, e = v.Save("infra", data)
		if e != nil {
			return Snapshot{}, e
		}
		router.InfraDigest = digest(data)
	}
	data, e := json.Marshal(router)
	if e != nil {
		return Snapshot{}, errCopy
	}
	report.Name, e = v.Save("router", data)
	if e != nil {
		return Snapshot{}, e
	}
	report.Infra = router.Infra
	report.Created = time.Now().Unix()
	return report, nil
}
func readSnapshot(v recovery.Vault, name string) (RouterImage, NetworkImage, []byte, error) {
	var r RouterImage
	var net NetworkImage
	b, e := v.Read("router", name)
	if e != nil || json.Unmarshal(b, &r) != nil || r.Version != 1 || len(r.Profile) == 0 {
		return r, net, nil, errCopy
	}
	for k, raw := range r.Modules {
		if strings.HasPrefix(k, "enrollment/") && strings.HasSuffix(k, ".json") {
			id := strings.TrimSuffix(strings.TrimPrefix(k, "enrollment/"), ".json")
			if !directory.ValidDevice(id, raw) {
				return r, net, nil, errCopy
			}
			continue
		}
		if !slices.Contains(extras, k) || len(raw) > 1<<20 {
			return r, net, nil, errCopy
		}
	}
	if r.Infra == "" && r.InfraDigest == "" {
		return r, net, nil, nil
	}
	if e = requireHistory(v, r.Rights); e != nil {
		return r, net, nil, e
	}
	b, e = v.Read("infra", r.Infra)
	if e != nil || digest(b) != r.InfraDigest || json.Unmarshal(b, &net) != nil || net.Version != 1 || len(net.Pairs) == 0 {
		return r, net, nil, errCopy
	}
	denied, e := revokedIDs(v)
	if e != nil {
		return r, net, nil, e
	}
	if e = checkClients(net, denied); e != nil {
		return r, net, nil, e
	}
	zip, e := v.Read("asset", net.Asset)
	if e != nil || digest(zip) != archives["x86_64"] {
		return r, net, nil, errCopy
	}
	return r, net, zip, nil
}
func safeWrite(root, name string, b []byte) error {
	// Only fixed, allowlisted names reach this point. A retry can reuse exact files.
	dir := root
	for _, part := range strings.Split(filepath.Dir(name), "/") {
		if part == "." {
			continue
		}
		dir = filepath.Join(dir, part)
		if e := os.Mkdir(dir, 0700); e != nil && !os.IsExist(e) || !private(dir, true) {
			return errInUse
		}
	}
	path := filepath.Join(root, name)
	if _, err := os.Lstat(path); !os.IsNotExist(err) {
		same, e := read(path, int64(len(b)))
		if e != nil || !bytes.Equal(same, b) {
			return errInUse
		}
		return nil
	}
	return (&manager{home: dir}).store(filepath.Base(path), b)
}
func stagePairs(root string, n NetworkImage, zip []byte) error {
	for name, im := range n.Pairs {
		if !eligibleNode(name) {
			return errPair
		}
		dir := filepath.Join(root, name)
		if e := os.Mkdir(dir, 0700); e != nil {
			return errPair
		}
		for k, b := range im.Files {
			if (!pairFile.MatchString(k) && !memberFile.MatchString(k)) || len(b) > 65536 {
				return errPair
			}
			if e := safeWrite(dir, k, b); e != nil {
				return e
			}
		}
		if e := safeWrite(dir, "xray.zip", zip); e != nil {
			return e
		}
		if _, e := capturePair(dir, &Snapshot{}, false); e != nil {
			return e
		}
	}
	return nil
}
