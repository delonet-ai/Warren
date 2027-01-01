package remote

import (
	"slices"
	"strconv"
	"time"

	"warren/core/lab"
)

// The reverse link has two different identities. Only the router has the
// front credential. Only E initiates the independent registration on M.
func (p *hopPlan) addReverse(entry bool, addr string, ins, outs, rules *[]obj) {
	c := p.Reverse
	if entry {
		inbound := func(port int, tag string, key hopCredential, portal bool) obj {
			account := obj{"id": key.UUID, "flow": "xtls-rprx-vision"}
			if portal {
				account["reverse"] = obj{"tag": "reverse-link"}
			}
			return obj{"listen": addr, "port": port, "tag": tag, "protocol": "vless",
				"settings":       obj{"clients": []obj{account}, "decryption": "none"},
				"streamSettings": reality(obj{"target": "127.0.0.1:" + strconv.Itoa(p.Port+2), "serverNames": []string{p.serverName()}, "privateKey": key.Private, "shortIds": []string{key.SID}})}
		}
		*ins = append(*ins, inbound(p.Port+3, "reverse-general", c.Client, false), inbound(p.Port+4, "registration", c.Link, true))
		*rules = append(*rules, obj{"type": "field", "inboundTag": []string{"reverse-general"}, "source": []string{p.Source + "/32"}, "network": "tcp,udp", "outboundTag": "reverse-link"})
		return
	}
	*outs = append(*outs, obj{"tag": "register", "protocol": "vless", "settings": obj{"address": p.EntryIP, "port": p.Port + 4, "id": c.Link.UUID, "encryption": "none", "flow": "xtls-rprx-vision-udp443", "reverse": obj{"tag": "registered-general"}},
		"streamSettings": reality(obj{"serverName": p.serverName(), "password": c.Link.Public, "shortId": c.Link.SID, "fingerprint": "chrome"})})
	// This tag is provided only by Xray's authenticated reverse transport.
	// The same private-destination deny rule precedes both freedom routes.
	*rules = append(*rules, obj{"type": "field", "inboundTag": []string{"registered-general"}, "network": "tcp,udp", "outboundTag": "to-general"})
}

func (p *hopPlan) routes() lab.HopRoutes {
	r := lab.HopRoutes{Replace: p.Parent != "", Hop: p.endpoint(), Link: p.link(0), Exit: p.ExitIP}
	if p.Paths != nil {
		r.Direct = p.Paths.Direct
		r.Order = p.Paths.Order
		r.AutoReturn = p.Paths.AutoReturn
	}
	if p.Reverse != nil {
		r.Reverse = "reverse-" + p.routeID()[:12]
		r.ReturnLink = p.Reverse.Client.link(p.EntryIP, p.Port+3, p.serverName())
	}
	return r
}

func connected(m, e hopObservation) bool {
	for _, port := range m.ReverseLinks {
		if port > 0 && port <= 65535 && slices.Contains(e.ReverseLinks, port) {
			return true
		}
	}
	return false
}

// Bind a probe to the selected front on M. For C, M and E must report
// the same ephemeral port on the E-initiated connection, not B's listener.
// Xray keeps the M -> E UDP association alive after the isolated
// Mihomo client exits. Require exclusivity on the client-facing M side,
// and positive evidence for the requested transport on both hosts.
func reverseProof(base int, reverse, live bool, m, e hopObservation) error {
	if m.State != "running" || e.State != "running" || slices.Contains(m.Ports, base+1) {
		return errRole
	}
	for _, port := range e.Ports {
		if port != base && port != base+1 {
			return errRole
		}
	}
	if reverse {
		if !connected(m, e) || !slices.Contains(m.Ports, base+3) {
			return errRole
		}
		if !live && len(m.Ports) != 1 {
			return errRole
		}
	} else if (!live && len(m.Ports) != 1) || !slices.Contains(m.Ports, base) || !slices.Contains(e.Ports, base) {
		return errRole
	}
	return nil
}

func (h *hopController) waitRegistration() error {
	for i := 0; i < 5; i++ {
		m, e, err := h.observe()
		if err != nil {
			return err
		}
		if connected(m, e) {
			return nil
		}
		if i < 4 {
			time.Sleep(time.Second)
		}
	}
	return errRole
}

func (h *hopController) observe() (hopObservation, hopObservation, error) {
	m, err := h.node(true, "verify")
	if err != nil {
		return m, hopObservation{}, err
	}
	e, err := h.node(false, "verify")
	return m, e, err
}

func (h *hopController) liveHot() error {
	p := &h.p
	routes := p.routes()
	// A new generation starts with a closed gate. Allow the supervisor
	// to complete its first round, without forcing a selection.
	deadline := time.Now().Add(12 * time.Second)
	picked, err := lab.HopSelected(p.Generation, routes)
	for err != nil && p.Phase == "activating" && time.Now().Before(deadline) {
		time.Sleep(250 * time.Millisecond)
		picked, err = lab.HopSelected(p.Generation, routes)
	}
	if err != nil {
		return err
	}
	return lab.HopLive(p.ExitIP, func() error {
		if picked == routes.Direct {
			after, err := lab.HopSelected(p.Generation, routes)
			if err != nil || after != picked {
				return errStale
			}
			return nil
		}
		m, e, err := h.observe()
		if err != nil {
			return err
		}
		after, err := lab.HopSelected(p.Generation, routes)
		if err != nil || picked != after {
			return errStale
		}
		return reverseProof(p.Port, picked == routes.Reverse, true, m, e)
	})
}
