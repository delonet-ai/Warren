package remote

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"time"
	"warren/core/lab"
	"warren/core/recovery"
	"warren/core/routing"
)

func (p hopPlan) filename() string {
	if p.Client != "" {
		return "client-" + p.ID + ".json"
	}
	return "hop-" + p.ID + ".json"
}
func (p hopPlan) clientLink() string {
	if p.Client == "" || p.Phase != "active" {
		return ""
	}
	return p.Roles[0].Client.link(p.Host, p.Port, p.serverName())
}
func clientPlan(h *hopController, c BackupRequest) (hopPlan, error) {
	if !nodeIDPattern.MatchString(c.Client) || c.Port < 1024 || c.Port > 65533 || (!validOrigin(c.Host) && c.Host != h.m.dst.Address) || c.Source != "" && routing.ValidateEgressIPs([]string{c.Source}) != nil {
		return hopPlan{}, errTarget
	}
	p := hopPlan{Invited: c.Invited, Client: c.Client, Host: c.Host, ClientSource: c.Source, Persistent: true, Phase: "prepared", ID: randomID(), Owner: randomID(), Port: c.Port, EntryIP: h.m.dst.Address, ExitIP: h.e.dst.Address, EntryBinding: h.m.binding, ExitBinding: h.e.binding, Created: time.Now().Unix()}
	var e error
	if p.OriginM, e = newOrigin(); e != nil {
		return p, e
	}
	if p.OriginE, e = newOrigin(); e != nil {
		return p, e
	}
	for i := range p.Roles {
		if p.Roles[i].Client, e = newCredential(); e != nil {
			return p, e
		}
		if p.Roles[i].Link, e = newCredential(); e != nil {
			return p, e
		}
	}
	return p, nil
}

type clientView struct {
	Invited bool   `json:"invited,omitempty"`
	ID      string `json:"id"`
	Pair    string `json:"pair"`
	Name    string `json:"name"`
	Phase   string `json:"phase"`
	Port    int    `json:"port"`
}

func clients() []clientView {
	var out []clientView
	pairs, _ := os.ReadDir(pairRoot)
	for _, d := range pairs {
		if !d.IsDir() || !eligibleNode(d.Name()) {
			continue
		}
		dir := filepath.Join(pairRoot, d.Name())
		h, e := controllers(dir)
		if e != nil {
			continue
		}
		names, _ := os.ReadDir(dir)
		for _, f := range names {
			if !strings.HasPrefix(f.Name(), "client-") || !memberFile.MatchString(f.Name()) {
				continue
			}
			raw, e := read(filepath.Join(dir, f.Name()), 65536)
			if e != nil {
				continue
			}
			p, e := decodePlan(h, f.Name(), raw)
			if e != nil {
				continue
			}
			out = append(out, clientView{p.Invited, p.ID, d.Name(), p.Client, p.Phase, p.Port})
		}
	}
	return out
}
func getClient(c BackupRequest) (*hopController, error) {
	if !eligibleNode(c.Pair) || !idPattern.MatchString(c.ID) {
		return nil, errTarget
	}
	dir := filepath.Join(pairRoot, c.Pair)
	h, e := controllers(dir)
	if e != nil {
		return nil, e
	}
	name := "client-" + c.ID + ".json"
	raw, e := read(filepath.Join(dir, name), 65536)
	if e != nil {
		return nil, e
	}
	h.p, e = decodePlan(h, name, raw)
	return h, e
}
func provisionClient(c BackupRequest) error {
	if !eligibleNode(c.Pair) {
		return errTarget
	}
	h, e := controllers(filepath.Join(pairRoot, c.Pair))
	if e != nil {
		return e
	}
	if c.ID != "" {
		h, e = getClient(c)
		if e != nil || h.p.Phase != "prepared" {
			return errStale
		}
	} else {
		for _, v := range clients() {
			if v.Pair == c.Pair && v.Name == c.Client && v.Phase != "revoked" {
				return errConflict
			}
		}
		if h.p, e = clientPlan(h, c); e != nil {
			return e
		}
		facts, e := h.node(true, "inspect")
		if e != nil {
			return e
		}
		if _, e = h.node(false, "inspect"); e != nil {
			return e
		}
		h.p.Source = facts.Caller
		h.p.Assignment = h.p.assignment()
		if e = h.save("prepared"); e != nil {
			return e
		}
	}
	for _, side := range []bool{false, true} {
		if _, e = h.node(side, "start"); e != nil {
			return e
		}
	}
	// A restricted source cannot be probed from this router. Verify the
	// independent control role, then require an end-to-end test from the client.
	for _, i := range []int{1, 0} {
		if i == 0 && h.p.ClientSource != "" && h.p.ClientSource != h.p.Source {
			continue
		}
		if _, e = lab.HopProbe(h.p.link(i), h.p.ExitIP, func() error { return h.witness(i) }); e != nil {
			return e
		}
	}
	h.p.Verified = time.Now().Unix()
	return h.save("active")
}

// Tombstones are written before any later snapshot. Losing the NAS must
// never prevent stopping a compromised connection.
func revokeClient(c BackupRequest) error {
	h, e := getClient(c)
	if e != nil {
		return e
	}
	if h.p.Phase == "revoked" {
		return nil
	}
	if e = h.save("revoking"); e != nil {
		return e
	}
	_, m := h.node(true, "stop")
	_, x := h.node(false, "stop")
	if m != nil || x != nil {
		return errRevoked
	}
	if h.p.Invited {
		if _, e := manageGrant(h, "withdraw"); e != nil {
			return errRevoked
		}
	}
	return h.save("revoked")
}
func revokedIDs(v recovery.Vault) (map[string]bool, error) {
	names, e := v.List("rights")
	if e != nil {
		return nil, e
	}
	denied := map[string]bool{}
	for _, n := range names {
		b, e := v.Read("rights", n)
		var ids []string
		if e != nil || json.Unmarshal(b, &ids) != nil || ids == nil {
			return nil, errRevoked
		}
		for _, id := range ids {
			if !idPattern.MatchString(id) {
				return nil, errRevoked
			}
			denied[id] = true
		}
	}
	return denied, nil
}
func recordRevocations(v recovery.Vault) error {
	denied, e := revokedIDs(v)
	if e != nil {
		return e
	}
	var add []string
	for _, c := range clients() {
		if (c.Phase == "revoked" || c.Phase == "revoking") && !denied[c.ID] {
			add = append(add, c.ID)
		}
	}
	if len(add) == 0 {
		return nil
	}
	b, _ := json.Marshal(add)
	_, e = v.Save("rights", b)
	return e
}
