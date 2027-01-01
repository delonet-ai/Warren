package remote

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"net/netip"
	"path/filepath"
	"strings"
	"time"
	"warren/core/recovery"
)

var errHistory = errors.New("история прав неполна. Верните все файлы rights из хранилища и повторите проверку")
var errDNSPending = errors.New("адрес входа не подтверждён. Проверьте DNS, дождитесь обновления кэша и повторите проверку без переноса VPS")

// Name is authenticated as associated data by Vault. Bind the exact set of
// records to each snapshot. Further revocations are always additive.
func requireHistory(v recovery.Vault, required []string) error {
	names, e := v.List("rights")
	if e != nil {
		return e
	}
	have := make(map[string]bool, len(names))
	for _, n := range names {
		have[n] = true
	}
	for _, n := range required {
		if !have[n] {
			return errHistory
		}
	}
	return nil
}

func checkClients(net NetworkImage, denied map[string]bool) error {
	for _, pair := range net.Pairs {
		for name, raw := range pair.Files {
			if !strings.HasPrefix(name, "client-") {
				continue
			}
			var p hopPlan
			if json.Unmarshal(raw, &p) != nil || p.Client == "" || p.filename() != name || !idPattern.MatchString(p.ID) {
				return errCopy
			}
			switch p.Phase {
			case "revoked":
				if !denied[p.ID] {
					return errHistory
				}
			case "active":
				if denied[p.ID] {
					return errRevoked
				}
			default:
				return errRevoked
			}
		}
	}
	return nil
}

// An archive cannot prove that a newer archive was not withheld. Recheck
// every grant at the surviving exit before writing to a clean device.
func attestClients(root string, network NetworkImage, attest func(*hopController) error) error {
	for pair, im := range network.Pairs {
		for name, raw := range im.Files {
			if !strings.HasPrefix(name, "client-") {
				continue
			}
			h, e := controllers(filepath.Join(root, pair))
			if e != nil {
				return e
			}
			if h.p, e = decodePlan(h, name, raw); e != nil {
				return e
			}
			if h.p.Phase != "revoked" && (h.p.Phase != "active" || attest(h) != nil) {
				return errRevoked
			}
		}
	}
	return nil
}

type addressLookup func(context.Context, string, string) ([]netip.Addr, error)

func checkClientAddress(p hopPlan, lookup addressLookup) error {
	if p.Phase != "active" || p.Client == "" {
		return errTarget
	}
	want, e := netip.ParseAddr(p.EntryIP)
	if e != nil || !want.Is4() {
		return errTarget
	}
	if p.Host == p.EntryIP {
		return nil
	}
	if !validOrigin(p.Host) {
		return errDNSPending
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	addrs, e := lookup(ctx, "ip", p.Host+".")
	if e != nil || len(addrs) == 0 {
		return errDNSPending
	}
	for _, ip := range addrs {
		if ip.Unmap() != want {
			return errDNSPending
		}
	}
	return nil
}
func checkClient(c BackupRequest) error {
	h, e := getClient(c)
	if e != nil {
		return e
	}
	if e = checkClientAddress(h.p, net.DefaultResolver.LookupNetIP); e != nil {
		return e
	}
	return checkExit(h, h, false)
}
