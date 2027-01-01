package lab

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"slices"
	"strings"
	"warren/core/routing"
)

// Read only the public binding and the mode. Keys never go to LuCI or the model.
func awgBindings() map[string]string {
	data, e := privateFile("/etc/warren/awg/server.json", 192<<10)
	if e != nil {
		return nil
	}
	var doc struct {
		Clients []struct{ Address, Public, Route string }
	}
	if json.Unmarshal(data, &doc) != nil {
		return nil
	}
	out := map[string]string{}
	for _, c := range doc.Clients {
		if (c.Route != "split" && c.Route != "general" && c.Route != "listed") || c.Public == "" {
			continue
		}
		h := sha256.Sum256([]byte(c.Public))
		out[c.Address] = hex.EncodeToString(h[:])
	}
	return out
}

// Reserve addresses referenced by both sides of a staged edit. A revoked
// client can be removed immediately without handing its address to a new key.
func AWGReserved() (map[string]bool, error) {
	s, _, e := OpenPersistent(PersistentRoot)
	if e != nil {
		return nil, e
	}
	snap, e := s.Status()
	if e != nil || snap.Record.Pending != nil {
		return nil, panelError("Дождитесь завершения изменения маршрутов")
	}
	r := snap.Record
	out := map[string]bool{}
	for _, id := range []string{r.Active, r.Desired} {
		if id == "" {
			continue
		}
		r.Active = id
		plan, _, _, e := s.PanelPlan(r, false)
		if e != nil {
			return nil, e
		}
		for _, d := range plan.Model.Settings.Devices {
			if d.Peer != "" {
				out[d.Source] = true
			}
		}
	}
	return out, nil
}

// A rollback or an imported generation can reference a previously revoked
// key. Deny that address before matching any rule, including DIRECT.
func bindDevices(config []byte, devices []routing.DeviceAccess, keys map[string]string) ([]byte, error) {
	var deny strings.Builder
	for _, d := range devices {
		if d.Peer != "" && keys[d.Source] != d.Peer {
			deny.WriteString("  - \"SRC-IP-CIDR," + d.Source + ",REJECT\"\n")
		}
	}
	if deny.Len() == 0 {
		return config, nil
	}
	const start = "\n\"rules\":\n"
	if bytes.Count(config, []byte(start)) != 1 {
		return nil, panelError("Не удалось защитить привязки AWG")
	}
	return bytes.Replace(config, []byte(start), []byte(start+deny.String()), 1), nil
}

func (ed *editor) editDevice(c PanelChange, keys map[string]string) error {
	d := *c.Device
	if c.Client != "" || c.Sequence == 0 || ed.binding.ProbeGroup != "general" || c.Feed != nil || c.Selection != nil || c.Routing != nil || c.Full != nil || c.DNS != "" || c.Upstream != "" || c.RuleOrder != nil || len(c.Exits)+len(c.Groups)+len(c.Lists) != 0 {
		return panelError("Настраивайте права одного устройства отдельно")
	}
	list := slices.Clone(ed.model.Settings.Devices)
	i := slices.IndexFunc(list, func(v routing.DeviceAccess) bool { return v.Source == d.Source })
	if d.Mode == "reset" {
		if i < 0 || list[i].Peer != d.Peer || len(d.Groups) > 0 || d.ViVPN != "" || d.Exclude || d.RainyDay || d.Resources != nil {
			return panelError("Проверьте сбрасываемые права")
		}
		ed.model.Settings.Devices = slices.Delete(list, i, i+1)
		return nil
	}
	if d.Peer != "" && (keys[d.Source] != d.Peer || i >= 0 && list[i].Peer != d.Peer) {
		return panelError("Изменился клиент AWG. Обновите страницу и проверьте привязку")
	}
	if i < 0 {
		list = append(list, d)
	} else {
		list[i] = d
	}
	ed.model.Settings.Devices = list
	return routing.Validate(ed.model)
}
