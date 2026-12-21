package lab

import (
	"context"
	"net"
	"net/netip"
	"strings"
	"time"
)

func canonicalHost(host string) bool {
	if len(host) < 1 || len(host) > 253 {
		return false
	}
	if _, e := netip.ParseAddr(host); e == nil {
		return false
	}
	for _, label := range strings.Split(host, ".") {
		if len(label) == 0 || len(label) > 63 || label[0] == '-' || label[len(label)-1] == '-' {
			return false
		}
		for _, r := range label {
			if (r < 'a' || r > 'z') && (r < '0' || r > '9') && r != '-' {
				return false
			}
		}
	}
	return true
}
func lookupBootstrap(ctx context.Context, host, server string) ([]netip.Addr, error) {
	resolver := &net.Resolver{PreferGo: true, Dial: func(ctx context.Context, network, _ string) (net.Conn, error) {
		// Respect TCP fallback; never inherit the parent's or host's DNS server.
		if strings.HasPrefix(network, "tcp") {
			network = "tcp4"
		} else {
			network = "udp4"
		}
		return (&net.Dialer{}).DialContext(ctx, network, net.JoinHostPort(server, "53"))
	}}
	return resolver.LookupNetIP(ctx, "ip4", host)
}
func (c *Controller) checkBootstrap() error {
	lookup := c.lookup
	if lookup == nil {
		lookup = lookupBootstrap
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	for _, target := range c.spec.Targets {
		if target.Host == "" {
			continue
		}
		matched := false
		for _, server := range c.spec.BootstrapDNS {
			addresses, e := lookup(ctx, target.Host, server)
			if e != nil || len(addresses) == 0 {
				continue
			}
			// A single frozen address makes endpoint fault injection complete. Multi-A
			// and changing DNS snapshots need a separate production contract.
			for _, address := range addresses {
				if address.String() != target.IP {
					return failure(3, "endpoint DNS отличается от lab snapshot")
				}
			}
			matched = true
			break
		}
		if !matched {
			return failure(4, "endpoint bootstrap DNS недоступен")
		}
	}
	return nil
}
