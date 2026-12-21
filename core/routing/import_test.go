package routing

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func extendedDomainLists(t *testing.T, m *Model, dir, group string) string {
	t.Helper()
	dest := t.TempDir()
	write := func(name string, data []byte) {
		if err := os.WriteFile(filepath.Join(dest, name), data, 0600); err != nil {
			t.Fatal(err)
		}
	}
	for _, l := range m.Lists {
		data, err := os.ReadFile(filepath.Join(dir, l.PathRef))
		if err != nil {
			t.Fatal(err)
		}
		write(l.PathRef, data)
	}
	for kind, data := range map[string]string{"domain-exact": "only.example.test", "domain-regex": `^task-asset-\S+-\d+\.media\.example\.test$`} {
		write(kind+".txt", []byte(data+"\n"))
		m.Lists = append(m.Lists, List{kind, "user", kind, kind + ".txt"})
		m.Rules = append(m.Rules, Rule{ID: kind, Owner: "user", Order: number(12), ListRef: kind, Phase: "priority", Action: "route", GroupRef: group})
	}
	return dest
}

func TestImportedDomainSemantics(t *testing.T) {
	base, c, dir := fixture(t)
	m := clone(base.model)
	dir = extendedDomainLists(t, &m, dir, "priority-exit")
	m.Settings.DNS.Nameservers = []string{"https://192.0.2.53/dns-query"}
	p := prepare(t, m, dir)
	for host, ruleID := range map[string]string{"ONLY.example.test.": "domain-exact", "sub.only.example.test": "device", "task-asset-x-42.media.example.test": "domain-regex", "task-asset-x-xy.media.example.test": "device"} {
		got, e := p.Explain(Query{Source: "192.0.2.42", Domain: host, Destination: "203.0.113.111"})
		if e != nil || got.RuleID != ruleID {
			t.Fatal(host, got, e)
		}
	}
	for id, cred := range c {
		cred.Flow = "none"
		c[id] = cred
	}
	_, files := compile(t, p, c)
	yaml := string(files["mihomo.yaml"])
	if strings.Contains(yaml, `"flow":`) || !strings.Contains(yaml, m.Settings.DNS.Nameservers[0]) {
		t.Fatal("flow or DNS changed")
	}
	if string(files["lists/lst-domain-exact.txt"]) != "only.example.test\n" || !strings.HasPrefix(string(files["lists/lst-domain-regex.txt"]), "DOMAIN-REGEX,^") {
		t.Fatal("provider")
	}
	for _, v := range []string{`.*`, `^(a+)+$`, `^foo-\S+-\d+\.test\.example$,DIRECT`, `^foo-\S+-\d+\.test\.example$#`} {
		if _, e := NormalizeEntry("domain-regex", v); e == nil {
			t.Fatal("unsafe regex accepted")
		}
	}
	for _, v := range []string{"https://example.test/dns-query", "https://192.0.2.1/dns-query#skip-cert-verify", "http://192.0.2.1/dns-query", "https://192.0.2.1:443/dns-query"} {
		if _, e := DNSAddress(v); e == nil {
			t.Fatal("unsafe upstream accepted")
		}
	}
	m.Settings.DNS.Bootstrap = m.Settings.DNS.Nameservers
	if Validate(m) == nil {
		t.Fatal("DoH bootstrap accepted")
	}
}
