package remote

import (
	"crypto/ecdh"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"math/big"
	"net/url"
	"strconv"
	"strings"
	"time"
)

const hopSNI = "origin.warren.test"

// Loopback TLS origin for REALITY. Independent per node, with no external
// target or browser trust anchor. It is never a forwarding route.
type hopOrigin struct{ Cert, Key []string }

func newOrigin() (hopOrigin, error) { return originFor(hopSNI) }
func originFor(name string) (hopOrigin, error) {
	key, e := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if e != nil {
		return hopOrigin{}, errHost
	}
	now := time.Now()
	tmpl := &x509.Certificate{SerialNumber: big.NewInt(now.UnixNano()), DNSNames: []string{name}, NotBefore: now.Add(-time.Hour), NotAfter: now.AddDate(1, 0, 0), KeyUsage: x509.KeyUsageDigitalSignature, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}}
	der, e := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if e != nil {
		return hopOrigin{}, errHost
	}
	raw, e := x509.MarshalECPrivateKey(key)
	if e != nil {
		return hopOrigin{}, errHost
	}
	lines := func(t string, b []byte) []string {
		return strings.Split(strings.TrimSpace(string(pem.EncodeToMemory(&pem.Block{Type: t, Bytes: b}))), "\n")
	}
	return hopOrigin{lines("CERTIFICATE", der), lines("EC PRIVATE KEY", raw)}, nil
}

type hopCredential struct{ UUID, Private, Public, SID string }
type hopRole struct{ Client, Link hopCredential }

func newCredential() (hopCredential, error) {
	key, err := ecdh.X25519().GenerateKey(rand.Reader)
	if err != nil {
		return hopCredential{}, errHost
	}
	var b [16]byte
	rand.Read(b[:])
	b[6] = (b[6] & 15) | 64
	b[8] = (b[8] & 63) | 128
	id := fmt.Sprintf("%x-%x-%x-%x-%x", b[:4], b[4:6], b[6:8], b[8:10], b[10:])
	enc := base64.RawURLEncoding.EncodeToString
	return hopCredential{id, enc(key.Bytes()), enc(key.PublicKey().Bytes()), randomID()[:16]}, nil
}

func (c hopCredential) link(ip string, port int, name string) string {
	v := url.Values{"security": {"reality"}, "type": {"tcp"}, "encryption": {"none"}, "flow": {"xtls-rprx-vision"}, "sni": {name}, "pbk": {c.Public}, "sid": {c.SID}, "fp": {"chrome"}}
	return fmt.Sprintf("vless://%s@%s:%d?%s", c.UUID, ip, port, v.Encode())
}

type obj = map[string]any

func reality(settings obj) obj {
	return obj{"network": "raw", "security": "reality", "realitySettings": settings}
}

// Each role has a distinct listener and key on BOTH legs. There is no
// freedom outbound on the entry, and no shared credential between roles.
func (p *hopPlan) config(entry bool, addr, exit string) []byte {
	var ins, rules []obj
	outs := []obj{{"protocol": "blackhole", "tag": "deny"}}
	origin := p.OriginM
	peer := p.Source
	if !entry {
		origin = p.OriginE
		peer = p.EntryIP
	}
	for i, role := range p.Roles {
		tag := []string{"general", "control"}[i]
		port := p.Port + i
		c := role.Link
		if entry {
			c = role.Client
		}
		ins = append(ins, obj{"listen": addr, "port": port, "tag": tag, "protocol": "vless", "settings": obj{
			"clients": []obj{{"id": c.UUID, "flow": "xtls-rprx-vision"}}, "decryption": "none"},
			"streamSettings": reality(obj{"target": "127.0.0.1:" + strconv.Itoa(p.Port+2), "serverNames": []string{p.serverName()}, "privateKey": c.Private, "shortIds": []string{c.SID}})})
		out := obj{"tag": "to-" + tag}
		if entry {
			out["protocol"] = "vless"
			out["settings"] = obj{"address": exit, "port": port, "id": role.Link.UUID, "encryption": "none", "flow": "xtls-rprx-vision-udp443"}
			out["streamSettings"] = reality(obj{"serverName": p.serverName(), "password": role.Link.Public, "shortId": role.Link.SID, "fingerprint": "chrome"})
		} else {
			out["protocol"] = "freedom"
			out["settings"] = obj{"domainStrategy": "UseIPv4"}
		}
		outs = append(outs, out)
		rule := obj{"type": "field", "inboundTag": []string{tag}, "source": []string{peer + "/32"}, "network": "tcp,udp", "outboundTag": "to-" + tag}
		// Only the dedicated client's authenticated public listener can roam.
		if entry && i == 0 && p.Client != "" {
			if p.ClientSource == "" {
				delete(rule, "source")
			} else {
				rule["source"] = []string{p.ClientSource + "/32"}
			}
		}
		rules = append(rules, rule)
	}
	if p.Reverse != nil {
		p.addReverse(entry, addr, &ins, &outs, &rules)
	}
	if !entry {
		// Never relay to local services, cloud metadata or the two VPS themselves.
		blocked := []string{"0.0.0.0/8", "10.0.0.0/8", "100.64.0.0/10", "127.0.0.0/8", "169.254.0.0/16", "172.16.0.0/12", "192.168.0.0/16", "198.18.0.0/15", "224.0.0.0/3", "::/0", addr + "/32", peer + "/32"}
		rules = append([]obj{{"type": "field", "ip": blocked, "outboundTag": "deny"}}, rules...)
	}
	ins = append(ins, obj{"listen": "127.0.0.1", "port": p.Port + 2, "tag": "origin", "protocol": "vless",
		"settings":       obj{"clients": []obj{}, "decryption": "none"},
		"streamSettings": obj{"network": "raw", "security": "tls", "tlsSettings": obj{"minVersion": "1.3", "alpn": []string{"h2"}, "certificates": []obj{{"certificate": origin.Cert, "key": origin.Key}}}}})
	data, _ := json.Marshal(obj{"dns": obj{"queryStrategy": "UseIPv4", "servers": []string{"localhost"}}, "log": obj{"loglevel": "none", "access": "none"}, "inbounds": ins, "outbounds": outs,
		"routing": obj{"domainStrategy": "IPOnDemand", "rules": rules}})
	return data
}

func (p *hopPlan) endpoint() string { return "hop-" + p.routeID()[:12] }
func (p *hopPlan) link(index int) string {
	return p.Roles[index].Client.link(p.EntryIP, p.Port+index, p.serverName())
}

// v1 records bind the helper digest as part of the stored plan. A helper
// upgrade does not change the resources created on the two servers. Check
// the original digest only as a schema ID, never as an executable pin.
const reverseV2 = "e514efe5f8d2343953b7987227abea5ca3d52277260cb976119982eb4a2b85e4"
const reverseV1 = "3aba1ee7d7edced924165ea818efc5b49a929216711fbb4b8c710c2eb36f2c72"

func (p *hopPlan) matchesAssignment() bool {
	return p.Assignment == p.assignment() || p.Reverse != nil && (p.Assignment == p.assignmentFor(reverseV1) || p.Assignment == p.assignmentFor(reverseV2))
}
func (p *hopPlan) assignment() string { return p.assignmentFor(hopHelper) }
func (p *hopPlan) assignmentFor(helper string) string {
	// Existing single-path operations retain their original version and
	// resource names. Only the currently pinned SSH helper can be executed.
	schema, adapter := "hop-v1", "87b6a474f0a53ea8869bacfe2e77efc850aa5892198a54d9b785555e9336a870"
	if p.Reverse != nil {
		schema, adapter = "hop-reverse-v1", helper
	}
	binding, _ := json.Marshal([]any{schema, adapter, hopUnit, p.EntryBinding, p.ExitBinding, p.Port, p.ID, p.Owner, p.Base, p.Sequence, p.Candidate, p.Persistent, p.Created,
		digest(p.config(true, p.EntryIP, p.ExitIP)), digest(p.config(false, p.ExitIP, p.ExitIP))})
	if p.Invited {
		binding = append(binding, []byte("directory-v1")...)
	}
	if p.Parent != "" {
		meta, _ := json.Marshal([]string{p.Parent, p.Root, p.Original, p.SNI})
		binding = append(binding, meta...)
	}
	if p.Paths != nil {
		encoded, _ := json.Marshal(p.Paths)
		return digest(append(binding, encoded...))
	}
	return digest(binding)
}
