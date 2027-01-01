package routing

import (
	"bytes"
	"encoding/json"
	"fmt"
	"math/rand/v2"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
)

func fixture(t *testing.T) (Prepared, map[string]Credential, string) {
	t.Helper()
	m, e := ReadModel("../../docs/warren-next/examples/routing-policy.json")
	if e != nil {
		t.Fatal(e)
	}
	dir := t.TempDir()
	for _, l := range m.Lists {
		b, e := os.ReadFile("../../docs/warren-next/examples/lists/" + l.PathRef)
		if e != nil {
			t.Fatal(e)
		}
		if e = os.WriteFile(filepath.Join(dir, l.PathRef), b, 0600); e != nil {
			t.Fatal(e)
		}
	}
	p, e := Load(m, dir)
	if e != nil {
		t.Fatal(e)
	}
	creds := map[string]Credential{}
	short := "0123456789abcdef"
	for _, ep := range m.Endpoints {
		creds[ep.CredentialRef] = Credential{1, "deadc0de-1234-4234-8234-123456789abc", "origin.example.test", strings.Repeat("A", 43), &short, "chrome", "xtls-rprx-vision", "xudp"}
	}
	return p, creds, dir
}
func clone(m Model) Model { var out Model; _ = json.Unmarshal(jsonBytes(m), &out); return out }
func number(n int) *int   { return &n }
func rule(m *Model, id string) *Rule {
	for i := range m.Rules {
		if m.Rules[i].ID == id {
			return &m.Rules[i]
		}
	}
	panic("no fixture rule")
}
func prepare(t *testing.T, m Model, dir string) Prepared {
	t.Helper()
	p, e := Load(m, dir)
	if e != nil {
		t.Fatal(e)
	}
	return p
}
func compile(t *testing.T, p Prepared, c map[string]Credential) (Plan, map[string][]byte) {
	t.Helper()
	plan, files, e := Compile(p, c, nil)
	if e != nil {
		t.Fatal(e)
	}
	return plan, files
}

func TestPriorityDecisions(t *testing.T) {
	p, _, _ := fixture(t)
	cases := []struct{ name, source, domain, wantRule, wantAction, wantGroup string }{
		{"T01-priority-common", "192.0.2.43", "llm.example.test", "ai", "route", "priority-exit"},
		{"T02-priority-device", "192.0.2.42", "llm.example.test", "ai", "route", "priority-exit"},
		{"T04-block-exclusion-priority", "192.0.2.42", "blocked.example.test", "deny", "block", ""},
		{"T05-exclusion-priority-device", "192.0.2.42", "bank.example.test", "direct", "direct", ""},
		{"device-normal", "192.0.2.42", "common.example.test", "device", "route", "general"},
		{"normal", "192.0.2.43", "common.example.test", "general", "route", "general"},
		{"final", "192.0.2.43", "other.example.test", "final", "direct", ""},
		{"suffix-label-boundary", "192.0.2.43", "evilllm.example.test", "final", "direct", ""},
		{"subdomain", "192.0.2.43", "api.llm.example.test", "ai", "route", "priority-exit"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, e := p.Explain(Query{Source: tc.source, Domain: tc.domain})
			if e != nil {
				t.Fatal(e)
			}
			if got.State != "matched" || got.RuleID != tc.wantRule || got.Action != tc.wantAction || got.GroupRef != tc.wantGroup {
				t.Fatalf("unexpected decision: %+v", got)
			}
		})
	}
}
func TestExplainUncertaintyAndScope(t *testing.T) {
	p, _, _ := fixture(t)
	d, e := p.Explain(Query{Source: "192.0.2.42", Destination: "203.0.113.7"})
	if e != nil || d.State != "unknown" || len(d.UncertainRules) == 0 {
		t.Fatalf("cached real IP cannot imply hostname: %+v %v", d, e)
	}
	d, e = p.Explain(Query{Source: "198.51.100.1", Domain: "llm.example.test"})
	if e != nil || d.State != "unmanaged" {
		t.Fatalf("scope ignored: %+v", d)
	}
	d, e = p.Explain(Query{Source: "192.0.2.42", Interface: "wan", Domain: "llm.example.test"})
	if e != nil || d.State != "unmanaged" {
		t.Fatalf("interface ignored: %+v", d)
	}
	p.model.Settings.SourceInterfaces = append(p.model.Settings.SourceInterfaces, "awg0")
	d, e = p.Explain(Query{Source: "192.0.2.42", Domain: "llm.example.test"})
	if e != nil || d.State != "unknown" {
		t.Fatalf("missing interface guessed: %+v", d)
	}
}
func TestStableOrderAndGenericNames(t *testing.T) {
	p, c, dir := fixture(t)
	m := clone(p.model)
	for i := range m.Rules {
		if m.Rules[i].ID == "ai" {
			m.Rules[i].ID = "ordinary-profile"
		}
	}
	m.Rules = append(m.Rules, Rule{ID: "earlier", Owner: "user", Phase: "priority", Order: number(1), ListRef: "ai-domains", Action: "route", GroupRef: "general"})
	base := prepare(t, m, dir)
	plan, files := compile(t, base, c)
	for seed := uint64(0); seed < 20; seed++ {
		r := rand.New(rand.NewPCG(seed, 19))
		n := clone(m)
		r.Shuffle(len(n.Rules), func(i, j int) { n.Rules[i], n.Rules[j] = n.Rules[j], n.Rules[i] })
		r.Shuffle(len(n.Lists), func(i, j int) { n.Lists[i], n.Lists[j] = n.Lists[j], n.Lists[i] })
		r.Shuffle(len(n.Groups), func(i, j int) { n.Groups[i], n.Groups[j] = n.Groups[j], n.Groups[i] })
		r.Shuffle(len(n.Endpoints), func(i, j int) { n.Endpoints[i], n.Endpoints[j] = n.Endpoints[j], n.Endpoints[i] })
		prepared := prepare(t, n, dir)
		q, out := compile(t, prepared, c)
		if q.CandidateHash != plan.CandidateHash || !reflect.DeepEqual(files, out) {
			t.Fatal("array order changed output")
		}
		d, e := prepared.Explain(Query{Source: "192.0.2.42", Domain: "llm.example.test"})
		if e != nil || d.RuleID != "earlier" {
			t.Fatalf("order was not honored: %+v", d)
		}
	}
	// Equal numeric order is resolved by ID, without relying on array position.
	rule(&m, "earlier").Order = number(10)
	prepared := prepare(t, m, dir)
	d, _ := prepared.Explain(Query{Source: "192.0.2.42", Domain: "llm.example.test"})
	if d.RuleID != "earlier" {
		t.Fatalf("ID tiebreak failed: %+v", d)
	}
}
func TestStrictJSON(t *testing.T) {
	p, _, _ := fixture(t)
	valid := string(jsonBytes(p.model))
	cases := map[string][]byte{
		"unknown":           []byte(strings.Replace(valid, `"schema_version":1`, `"unknown":true,"schema_version":1`, 1)),
		"duplicate":         []byte(strings.Replace(valid, `"schema_version":1`, `"schema_version":1,"schema_version":1`, 1)),
		"escaped-duplicate": []byte(strings.Replace(valid, `"schema_version":1`, `"schema_version":1,"schema_\u0076ersion":1`, 1)),
		"case-alias":        []byte(strings.Replace(valid, `"schema_version":1`, `"SCHEMA_VERSION":1`, 1)),
		"case-alias-nested": []byte(strings.Replace(valid, `"final_action":"direct"`, `"Final_Action":"direct"`, 1)),
		"null":              []byte(strings.Replace(valid, `"settings":{`, `"settings":null,"other":{`, 1)),
		"trailing":          []byte(valid + ` {}`), "utf8": append([]byte(valid), 255),
		"too-large": []byte(strings.Repeat(" ", MaxModelBytes) + valid),
		"fraction":  []byte(strings.Replace(valid, `"schema_version":1`, `"schema_version":1.0`, 1)),
		"deep":      []byte(strings.Repeat("[", 70) + "0" + strings.Repeat("]", 70)),
	}
	for name, data := range cases {
		t.Run(name, func(t *testing.T) {
			if _, e := Decode(data); e == nil || ExitCode(e) != 2 {
				t.Fatalf("accepted invalid input: %v", e)
			}
		})
	}
	if _, e := Decode([]byte(valid)); e != nil {
		t.Fatal(e)
	}
}
func TestRejectUnsupportedOrDangerousModel(t *testing.T) {
	p, _, _ := fixture(t)
	cases := map[string]func(*Model){
		"schema": func(m *Model) { m.SchemaVersion = 2 }, "ipv6-open": func(m *Model) { m.Settings.BlockIPv6 = false },
		"traversal": func(m *Model) { m.Lists[0].PathRef = "../secrets" }, "empty-pool": func(m *Model) { m.Groups[0].Members = []string{} },
		"foreign-group-member": func(m *Model) { m.Groups[0].Members = []string{"DIRECT"} }, "fallback-direct": func(m *Model) { m.Groups[0].OnUnavailable = "direct" },
		"phase": func(m *Model) { m.Rules[0].Phase = "final" }, "action": func(m *Model) { m.Rules[0].Action = "direct" },
		"source-domain-dns": func(m *Model) { rule(m, "direct").SourceCIDRs = []string{"192.0.2.42/32"} },
		"outside-source":    func(m *Model) { rule(m, "device").SourceCIDRs = []string{"198.51.100.1/32"} },
		"empty-condition":   func(m *Model) { rule(m, "deny").ListRef = "" }, "missing-order": func(m *Model) { m.Rules[0].Order = nil },
		"out-of-range-order": func(m *Model) { m.Rules[0].Order = number(2147483648) },
		"unknown-list":       func(m *Model) { m.Rules[0].ListRef = "missing" }, "unknown-group": func(m *Model) { rule(m, "ai").GroupRef = "missing" },
		"duplicate-id": func(m *Model) { m.Endpoints = append(m.Endpoints, m.Endpoints[0]) }, "port": func(m *Model) { m.Endpoints[0].Port = 65536 },
		"endpoint-url": func(m *Model) { m.Endpoints[0].Server = "https://example.test" }, "credential-path": func(m *Model) { m.Endpoints[0].CredentialRef = "../password" },
		"probe-credentials": func(m *Model) { m.Groups[0].ProbeURL = "https://user:password@example.test" },
	}
	for name, mutate := range cases {
		t.Run(name, func(t *testing.T) {
			m := clone(p.model)
			mutate(&m)
			if e := Validate(m); e == nil || ExitCode(e) != 2 {
				t.Fatalf("bad model accepted: %v", e)
			}
		})
	}
}
func TestSnapshotsCanonicalEmptyCIDRAndSymlink(t *testing.T) {
	p, c, dir := fixture(t)
	before, files := compile(t, p, c)
	if e := os.WriteFile(filepath.Join(dir, "aitools.txt"), []byte("# comment\nLLM.Example.Test.\nllm.example.test\nbank.example.test\nblocked.example.test\n"), 0600); e != nil {
		t.Fatal(e)
	}
	q := prepare(t, p.model, dir)
	after, changed := compile(t, q, c)
	if before.CandidateHash != after.CandidateHash || !reflect.DeepEqual(files, changed) {
		t.Fatal("comments/case/duplicates changed semantic snapshot")
	}
	if e := os.WriteFile(filepath.Join(dir, "aitools.txt"), nil, 0600); e != nil {
		t.Fatal(e)
	}
	q = prepare(t, p.model, dir)
	d, _ := q.Explain(Query{Source: "192.0.2.42", Domain: "llm.example.test"})
	if d.RuleID != "device" {
		t.Fatalf("empty snapshot retained stale entries: %+v", d)
	}
	if e := os.WriteFile(filepath.Join(dir, "aitools.txt"), []byte("<html>error</html>"), 0600); e != nil {
		t.Fatal(e)
	}
	if _, e := Load(p.model, dir); e == nil {
		t.Fatal("HTML accepted")
	}
	outside := t.TempDir()
	if e := os.WriteFile(filepath.Join(outside, "list.txt"), []byte("private.example.test"), 0600); e != nil {
		t.Fatal(e)
	}
	if e := os.Symlink(outside, filepath.Join(dir, "escape")); e != nil {
		t.Fatal(e)
	}
	m := clone(p.model)
	for i := range m.Lists {
		if m.Lists[i].ID == "ai-domains" {
			m.Lists[i].PathRef = "escape/list.txt"
		}
	}
	if _, e := Load(m, dir); e == nil {
		t.Fatal("symlink escape accepted")
	}
	m = clone(p.model)
	m.Lists = []List{{"cidr", "user", "ipv4-cidr", "cidr.txt"}}
	m.Rules = []Rule{{ID: "cidr-route", Owner: "user", Phase: "priority", Order: number(1), ListRef: "cidr", Action: "route", GroupRef: "priority-exit"}}
	if e := os.WriteFile(filepath.Join(dir, "cidr.txt"), []byte("203.0.113.7/24\n203.0.113.0/24\n"), 0600); e != nil {
		t.Fatal(e)
	}
	q = prepare(t, m, dir)
	if q.snapshots["cidr"].Count != 1 {
		t.Fatal("CIDR not canonicalized")
	}
	d, _ = q.Explain(Query{Source: "192.0.2.43", Destination: "203.0.113.4"})
	if d.GroupRef != "priority-exit" {
		t.Fatalf("CIDR did not match: %+v", d)
	}
	d, _ = q.Explain(Query{Source: "192.0.2.43", Domain: "anything.test"})
	if d.State != "unknown" {
		t.Fatal("destination IP guessed")
	}
}
func TestCredentialSecrecyPermissionsAndRotation(t *testing.T) {
	p, c, _ := fixture(t)
	plan, files := compile(t, p, c)
	public := jsonBytes(plan)
	for _, cred := range c {
		if bytes.Contains(public, []byte(cred.UUID)) || bytes.Contains(public, []byte(cred.PublicKey)) {
			t.Fatal("credentials in public plan")
		}
		if !bytes.Contains(files["mihomo.yaml"], []byte(cred.UUID)) {
			t.Fatal("private YAML missing credentials")
		}
	}
	rotated := map[string]Credential{}
	for ref, cred := range c {
		cred.UUID = "12345678-1234-4234-8234-123456789abc"
		rotated[ref] = cred
	}
	other, changed := compile(t, p, rotated)
	if plan.CandidateHash != other.CandidateHash {
		t.Fatal("public hash is a secret oracle")
	}
	if bytes.Equal(files["manifest.json"], changed["manifest.json"]) {
		t.Fatal("private artifact digest did not bind credentials")
	}
	dir := t.TempDir()
	if e := os.Chmod(dir, 0700); e != nil {
		t.Fatal(e)
	}
	for ref, cred := range c {
		if e := os.WriteFile(filepath.Join(dir, ref+".json"), jsonBytes(cred), 0600); e != nil {
			t.Fatal(e)
		}
	}
	if _, e := ReadCredentials(p.model, dir); e != nil {
		t.Fatal(e)
	}
	first := p.model.Endpoints[0].CredentialRef
	path := filepath.Join(dir, first+".json")
	_ = os.Chmod(path, 0644)
	if _, e := ReadCredentials(p.model, dir); e == nil {
		t.Fatal("world-readable credentials accepted")
	}
	_ = os.Chmod(path, 0600)
	canary := "PRIVATE_CANARY_SHOULD_NEVER_APPEAR"
	bad := c[first]
	bad.UUID = canary
	_ = os.WriteFile(path, jsonBytes(bad), 0600)
	if _, e := ReadCredentials(p.model, dir); e == nil || strings.Contains(e.Error(), canary) {
		t.Fatalf("invalid credential error leaked value: %v", e)
	}
	if _, _, e := Compile(p, map[string]Credential{}, nil); e == nil {
		t.Fatal("missing credential accepted")
	}
}
func TestOfflineBundleIsCreateOnlyPrivateAndSelfContained(t *testing.T) {
	p, c, _ := fixture(t)
	plan, files := compile(t, p, c)
	parent := t.TempDir()
	out := filepath.Join(parent, "candidate")
	if e := WriteBundle(out, files); e != nil {
		t.Fatal(e)
	}
	if e := filepath.Walk(out, func(path string, s os.FileInfo, e error) error {
		if e != nil {
			return e
		}
		if s.Mode().Perm()&0077 != 0 {
			return fmt.Errorf("public file %s", path)
		}
		return nil
	}); e != nil {
		t.Fatal(e)
	}
	original, _ := os.ReadFile(filepath.Join(out, "mihomo.yaml"))
	if e := WriteBundle(out, map[string][]byte{"mihomo.yaml": []byte("clobber")}); e == nil || ExitCode(e) != 3 {
		t.Fatal("existing output not protected")
	}
	current, _ := os.ReadFile(filepath.Join(out, "mihomo.yaml"))
	if !bytes.Equal(original, current) {
		t.Fatal("existing output overwritten")
	}
	b, _ := os.ReadFile(filepath.Join(out, "plan.json"))
	old, e := ReadPreviousPlan(b)
	if e != nil {
		t.Fatal(e)
	}
	again, _, e := Compile(p, c, &old)
	if e != nil || len(again.Changes) != 0 {
		t.Fatalf("identical plan has changes: %+v %v", again.Changes, e)
	}
	if plan.ReadyToApply || plan.ExpectedRevision != nil || !plan.Platform.RequiresInventory {
		t.Fatal("offline plan falsely applicable")
	}
	if bytes.Contains(original, []byte("http://")) && strings.Contains(string(original), "type: http") {
		t.Fatal("remote provider")
	}
	if !bytes.Contains(original, []byte(`"path": "./lists/`)) || !bytes.Contains(original, []byte(`"empty-fallback": "REJECT"`)) {
		t.Fatal("bundle provider/group contract missing")
	}
}
func TestProfileMergeOwnershipConflictAndDiff(t *testing.T) {
	p, c, dir := fixture(t)
	base := p.model
	profile := Profile{SchemaVersion: 1, Owner: "profiles", ExpectedModelHash: ModelHash(base), Endpoints: []Endpoint{}, Groups: []Group{}, Lists: []List{}, Rules: []Rule{}}
	for _, v := range base.Groups {
		if v.Owner == "profiles" {
			profile.Groups = append(profile.Groups, v)
		}
	}
	for _, v := range base.Lists {
		if v.Owner == "profiles" {
			profile.Lists = append(profile.Lists, v)
		}
	}
	for _, v := range base.Rules {
		if v.Owner == "profiles" {
			profile.Rules = append(profile.Rules, v)
		}
	}
	merged, e := MergeProfile(base, profile)
	if e != nil {
		t.Fatal(e)
	}
	a, _ := compile(t, p, c)
	b, _, e := Compile(prepare(t, merged, dir), c, &a)
	if e != nil || len(b.Changes) != 0 {
		t.Fatal("idempotent profile changed result")
	}
	bad := profile
	bad.ExpectedModelHash = strings.Repeat("0", 64)
	if _, e = MergeProfile(base, bad); e == nil || ExitCode(e) != 3 {
		t.Fatal("stale model accepted")
	}
	bad = profile
	bad.Endpoints = append(bad.Endpoints, Endpoint{ID: base.Endpoints[0].ID, Owner: "profiles", Type: "vless-reality", Server: "other.example.test", Port: 443, CredentialRef: "lab-main"})
	if _, e = MergeProfile(base, bad); e == nil || ExitCode(e) != 3 {
		t.Fatal("user endpoint overwritten")
	}
	changed := clone(base)
	rule(&changed, "ai").Order = number(9)
	b, _, e = Compile(prepare(t, changed, dir), c, &a)
	if e != nil {
		t.Fatal(e)
	}
	if !slices.Contains(b.Changes, Change{"rule/ai", "updated"}) {
		t.Fatalf("diff missing rule: %+v", b.Changes)
	}
	bad = profile
	bad.Groups = []Group{}
	if _, e = MergeProfile(base, bad); e == nil {
		t.Fatal("profile removed user dependency")
	}
}
func TestSnapshotBudgets(t *testing.T) {
	p, _, dir := fixture(t)
	path := filepath.Join(dir, "oversize.txt")
	f, e := os.Create(path)
	if e != nil {
		t.Fatal(e)
	}
	e = f.Truncate(MaxListBytes + 1)
	_ = f.Close()
	if e != nil {
		t.Fatal(e)
	}
	m := clone(p.model)
	m.Lists[0].PathRef = "oversize.txt"
	if _, e = Load(m, dir); e == nil || ExitCode(e) != 2 {
		t.Fatal("oversize list accepted")
	}
}

func TestManagedSourceUnionAndHoles(t *testing.T) {
	p, _, _ := fixture(t)
	m := clone(p.model)
	m.Settings.ManagedSources = []string{"192.0.2.0/25", "192.0.2.128/25"}
	rule(&m, "device").SourceCIDRs = []string{"192.0.2.0/24"}
	if e := Validate(m); e != nil {
		t.Fatal("source inside union rejected:", e)
	}
	m.Settings.ManagedSources = []string{"192.0.2.0/26", "192.0.2.128/25"}
	if e := Validate(m); e == nil {
		t.Fatal("source includes unmanaged hole")
	}
}
func TestPreviousPlanTamperAndCumulativeBudget(t *testing.T) {
	p, c, dir := fixture(t)
	plan, _ := compile(t, p, c)
	tampered := plan
	tampered.Platform.DisableOffload = false
	if _, e := ReadPreviousPlan(pretty(tampered)); e == nil {
		t.Fatal("tampered platform plan accepted")
	}
	b := pretty(plan)
	b = bytes.Replace(b, []byte(`"ready_to_apply": false`), []byte(`"ready_to_apply": true`), 1)
	if _, e := ReadPreviousPlan(b); e == nil {
		t.Fatal("applicable previous plan accepted")
	}
	m := clone(p.model)
	m.Lists = []List{}
	m.Rules = []Rule{}
	for i := 0; i < 5; i++ {
		m.Lists = append(m.Lists, List{fmt.Sprintf("large-%d", i), "user", "domain-suffix", "large.txt"})
	}
	if e := os.WriteFile(filepath.Join(dir, "large.txt"), []byte("#"+strings.Repeat("x", MaxListBytes-1)), 0600); e != nil {
		t.Fatal(e)
	}
	if _, e := Load(m, dir); e == nil || ExitCode(e) != 2 {
		t.Fatal("cumulative snapshot budget not enforced")
	}
}

func BenchmarkLoadAndExplain(b *testing.B) {
	dir := b.TempDir()
	entries := make([]string, 100000)
	for i := range entries {
		entries[i] = fmt.Sprintf("d%d.example.test", i)
	}
	if e := os.WriteFile(filepath.Join(dir, "large.txt"), []byte(strings.Join(entries, "\n")), 0600); e != nil {
		b.Fatal(e)
	}
	m, e := ReadModel("../../docs/warren-next/examples/routing-policy.json")
	if e != nil {
		b.Fatal(e)
	}
	m.Lists = []List{{"large", "user", "domain-suffix", "large.txt"}}
	m.Rules = []Rule{{ID: "large", Owner: "user", Phase: "priority", Order: number(1), ListRef: "large", Action: "route", GroupRef: "general"}}
	b.ReportAllocs()
	b.ResetTimer()
	for range b.N {
		p, e := Load(m, dir)
		if e != nil {
			b.Fatal(e)
		}
		d, e := p.Explain(Query{Source: "192.0.2.43", Domain: "d99999.example.test"})
		if e != nil || d.GroupRef != "general" {
			b.Fatalf("large list: %+v %v", d, e)
		}
	}
}

func TestSnapshotMutationCannotForgeCandidateBinding(t *testing.T) {
	p, c, _ := fixture(t)
	s := p.snapshots["ai-domains"]
	s.Entries = append([]string{}, s.Entries...)
	s.Entries[0] = "attacker.example.test"
	p.snapshots["ai-domains"] = s
	if _, _, e := Compile(p, c, nil); e == nil {
		t.Fatal("snapshot content changed without digest invalidation")
	}
}
func FuzzDecode(f *testing.F) {
	f.Add([]byte(`{"schema_version":1}`))
	f.Add([]byte(`null`))
	f.Add([]byte(`{"settings":{},"Settings":{}}`))
	if b, e := os.ReadFile("../../docs/warren-next/examples/routing-policy.json"); e == nil {
		f.Add(b)
	}
	f.Fuzz(func(t *testing.T, data []byte) {
		m, e := Decode(data)
		if e != nil {
			return
		}
		again, e := Decode(jsonBytes(m))
		if e != nil || ModelHash(m) != ModelHash(again) {
			t.Fatal("decoded model is not stable")
		}
	})
}

func TestPublicPlanDoesNotExposePreparedStorage(t *testing.T) {
	p, c, _ := fixture(t)
	before := ModelHash(p.model)
	plan, _ := compile(t, p, c)
	for _, s := range plan.Snapshots {
		if s.Entries != nil || s.lookup != nil {
			t.Fatal("public plan exposed snapshot storage")
		}
	}
	plan.Model.Groups[0].Members[0] = "foreign"
	if ModelHash(p.model) != before {
		t.Fatal("public model aliases prepared model")
	}
}

func TestLoadAndCompilePreserveCallerInput(t *testing.T) {
	p, c, dir := fixture(t)
	m := clone(p.model)
	slices.Reverse(m.Groups)
	slices.Reverse(m.Rules)
	before := string(jsonBytes(m))
	prepared := prepare(t, m, dir)
	if string(jsonBytes(m)) != before {
		t.Fatal("Load sorted caller-owned slices in place")
	}
	plan, _ := compile(t, prepared, c)
	plan.Model.Rules[0].ID = "changed"
	if string(jsonBytes(m)) != before {
		t.Fatal("Compile exposed caller-owned slices")
	}
}

func TestLabDNSAndFakeIPCache(t *testing.T) {
	p, c, _ := fixture(t)
	_, normal, e := Compile(p, c, nil)
	if e != nil {
		t.Fatal(e)
	}
	_, lab, e := CompileLab(p, c, "192.0.2.1")
	if e != nil {
		t.Fatal(e)
	}
	for _, v := range []struct {
		files         map[string][]byte
		listen, cache string
	}{
		{normal, "127.0.0.1:1053", "false"}, {lab, "192.0.2.1:1053", "true"},
	} {
		text := string(v.files["mihomo.yaml"])
		if !strings.Contains(text, v.listen) || !strings.Contains(text, `"store-fake-ip": `+v.cache) {
			t.Fatal("wrong DNS/cache mode", text)
		}
	}
	for _, address := range []string{"0.0.0.0", "127.0.0.1", "::1", "invalid"} {
		if _, _, e := CompileLab(p, c, address); e == nil {
			t.Fatal("invalid DNS listener accepted", address)
		}
	}
}

func TestLabBootstrapGroupIsExplicit(t *testing.T) {
	p, c, _ := fixture(t)
	if _, _, e := CompileLabBootstrap(p, c, "192.0.2.1", "unknown"); e == nil {
		t.Fatal("unknown bootstrap group accepted")
	}
	_, normal, e := CompileLab(p, c, "192.0.2.1")
	if e != nil {
		t.Fatal(e)
	}
	if strings.Contains(string(normal["mihomo.yaml"]), "w2-bootstrap") {
		t.Fatal("bootstrap listener enabled implicitly")
	}
	_, boot, e := CompileLabBootstrap(p, c, "192.0.2.1", p.model.Groups[0].ID)
	if e != nil {
		t.Fatal(e)
	}
	text := string(boot["mihomo.yaml"])
	if !strings.Contains(text, `"proxy": "`+groupName(p.model.Groups[0].ID)+`"`) || !strings.Contains(text, `"port": 1537`) || !strings.Contains(text, `"listen": "127.0.0.1"`) {
		t.Fatal("bootstrap proxy not pinned to a local listener and group")
	}
	var manifest struct {
		Digests map[string]string `json:"artifact_sha256"`
	}
	if e = json.Unmarshal(boot["manifest.json"], &manifest); e != nil {
		t.Fatal(e)
	}
	if manifest.Digests["mihomo.yaml"] != hash(boot["mihomo.yaml"]) {
		t.Fatal("bootstrap listener not bound by artifact manifest")
	}
}

func TestCachedRealIPPolicy(t *testing.T) {
	p, creds, dir := fixture(t)
	const lan = "192.168.1.1"
	for _, enabled := range []bool{false, true} {
		_, artifacts, err := renderEngine(p, creds, nil, lan, true, "", "", enabled)
		if err != nil {
			t.Fatal(err)
		}
		raw := artifacts["mihomo.yaml"]
		if _, err = ReopenSplit(p, raw, lan, ""); err != nil {
			t.Fatal("cannot reopen installed profile", err)
		}
		if _, err = ReopenSplit(p, append(raw, '\n'), lan, ""); err == nil {
			t.Fatal("accepted modified engine config")
		}
	}
	m := clone(p.model)
	m.Lists = append(m.Lists, List{ID: "net", Owner: "user", Kind: "ipv4-cidr", PathRef: "ip.txt"})
	m.Rules = append(m.Rules, Rule{ID: "net", Owner: "user", Phase: "block", Order: number(99), ListRef: "net", Action: "block"})
	if e := os.WriteFile(filepath.Join(dir, "ip.txt"), []byte("203.0.113.0/24\n"), 0600); e != nil {
		t.Fatal(e)
	}
	_, files := compile(t, prepare(t, m, dir), creds)
	config := string(files["mihomo.yaml"])
	for _, want := range []string{`"parse-pure-ip": true`, `"force-dns-mapping": false`, `"override-destination": false`, `"rule-set:lst-net"`, `- "198.18.0.0/16"`, `"TLS":`, `"QUIC":`} {
		if !strings.Contains(config, want) {
			t.Errorf("missing %s", want)
		}
	}
	for _, phase := range []string{"device", "exclusion"} {
		sub := clone(m)
		sub.Rules = slices.DeleteFunc(sub.Rules, func(r Rule) bool { return r.Phase == phase })
		_, files := compile(t, prepare(t, sub, dir), creds)
		if strings.Contains(string(files["mihomo.yaml"]), "parse-pure-ip") {
			t.Fatalf("unexpected sniffing without %s", phase)
		}
	}
}
