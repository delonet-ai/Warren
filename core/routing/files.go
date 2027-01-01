package routing

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/netip"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"syscall"
	"unicode/utf8"
)

type Snapshot struct {
	ID       string   `json:"id"`
	Kind     string   `json:"kind"`
	SHA256   string   `json:"sha256"`
	Entries  []string `json:"-"`
	Count    int      `json:"count"`
	lookup   map[string]bool
	patterns []*regexp.Regexp
}
type Prepared struct {
	geo       map[string]*GeoPolicy
	model     Model
	snapshots map[string]Snapshot
}
type Credential struct {
	SchemaVersion  int     `json:"schema_version"`
	UUID           string  `json:"uuid"`
	ServerName     string  `json:"server_name"`
	PublicKey      string  `json:"public_key"`
	ShortID        *string `json:"short_id"`
	Fingerprint    string  `json:"client_fingerprint"`
	Flow           string  `json:"flow"`
	PacketEncoding string  `json:"packet_encoding"`
}

var uuidPattern = regexp.MustCompile(`^[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}$`)

func hash(data []byte) string { h := sha256.Sum256(data); return hex.EncodeToString(h[:]) }
func jsonBytes(v any) []byte  { b, _ := json.Marshal(v); return b }
func readFile(f *os.File, limit int) ([]byte, error) {
	defer f.Close()
	s, e := f.Stat()
	if e != nil || !s.Mode().IsRegular() {
		return nil, unavailable("нужен обычный читаемый файл")
	}
	if s.Size() > int64(limit) {
		return nil, invalid("file", "превышен лимит размера")
	}
	b, e := io.ReadAll(io.LimitReader(f, int64(limit)+1))
	if e != nil {
		return nil, unavailable("не удалось прочитать файл")
	}
	if len(b) > limit {
		return nil, invalid("file", "превышен лимит размера")
	}
	return b, nil
}
func ReadInput(path string, limit int) ([]byte, error) {
	f, e := os.OpenFile(path, os.O_RDONLY|syscall.O_NONBLOCK, 0)
	if e != nil {
		return nil, unavailable("не удалось открыть входной файл")
	}
	return readFile(f, limit)
}
func ReadModel(path string) (Model, error) {
	b, e := ReadInput(path, MaxModelBytes)
	if e != nil {
		return Model{}, e
	}
	return Decode(b)
}

// OpenRoot confines resolution even if a child is replaced during the check.
// Symlinks inside the explicitly chosen root are additionally rejected.
func confined(root *os.Root, ref string) (*os.File, error) {
	if !safeRef(ref) {
		return nil, invalid("path_ref", "небезопасный путь")
	}
	parts := strings.Split(ref, "/")
	for i := range parts {
		s, e := root.Lstat(strings.Join(parts[:i+1], "/"))
		if e != nil {
			return nil, unavailable("файл под доверенным корнем не найден")
		}
		if s.Mode()&os.ModeSymlink != 0 {
			return nil, invalid("path_ref", "symlink не допускается")
		}
		if i == len(parts)-1 && !s.Mode().IsRegular() {
			return nil, invalid("path_ref", "нужен обычный файл")
		}
	}
	f, e := root.OpenFile(ref, os.O_RDONLY|syscall.O_NONBLOCK, 0)
	if e != nil {
		return nil, unavailable("файл под доверенным корнем не читается")
	}
	return f, nil
}
func Load(m Model, listDir string) (Prepared, error) {
	if e := Validate(m); e != nil {
		return Prepared{}, e
	}
	m = normalize(m)
	out := Prepared{nil, m, map[string]Snapshot{}}
	if len(m.Lists) == 0 {
		return out, nil
	}
	root, e := os.OpenRoot(listDir)
	if e != nil {
		return out, unavailable("не удалось открыть каталог списков")
	}
	defer root.Close()
	total := 0
	patternCount := 0
	for _, l := range m.Lists {
		f, e := confined(root, l.PathRef)
		if e != nil {
			return out, e
		}
		b, e := readFile(f, MaxListBytes)
		if e != nil {
			return out, e
		}
		total += len(b)
		if total > MaxTotalListBytes {
			return out, invalid("lists", "превышен общий бюджет 32 MiB")
		}
		if !utf8.Valid(b) {
			return out, invalid("list "+l.ID, "неверная кодировка UTF-8")
		}
		entries := map[string]bool{}
		var patterns []*regexp.Regexp
		for i, line := range strings.Split(string(b), "\n") {
			line = strings.TrimSpace(line)
			if line == "" || strings.HasPrefix(line, "#") {
				continue
			}
			value, err := NormalizeEntry(l.Kind, line)
			if err != nil {
				return out, invalid(fmt.Sprintf("list %s, строка %d", l.ID, i+1), "неподдержанная запись")
			}
			if l.Kind == "domain-regex" && !entries[value] {
				patternCount++
				if patternCount > 64 {
					return out, invalid("lists", "не более 64 шаблонов")
				}
				patterns = append(patterns, regexp.MustCompile(value))
			}
			entries[value] = true
		}
		normalized := make([]string, 0, len(entries))
		for s := range entries {
			normalized = append(normalized, s)
		}
		slices.Sort(normalized)
		sum := hash(jsonBytes(struct {
			Kind    string
			Entries []string
		}{l.Kind, normalized}))
		out.snapshots[l.ID] = Snapshot{ID: l.ID, Kind: l.Kind, SHA256: sum, Entries: normalized, Count: len(normalized), lookup: entries, patterns: patterns}
	}
	return out, nil
}
func ReadCredentials(m Model, dir string) (map[string]Credential, error) {
	out := map[string]Credential{}
	if len(m.Endpoints) == 0 {
		return out, nil
	}
	info, e := os.Stat(dir)
	if e != nil || !info.IsDir() {
		return nil, unavailable("каталог credentials недоступен")
	}
	if info.Mode().Perm()&0077 != 0 {
		return nil, invalid("credentials", "каталог должен иметь права 0700")
	}
	root, e := os.OpenRoot(dir)
	if e != nil {
		return nil, unavailable("каталог credentials недоступен")
	}
	defer root.Close()
	for _, endpoint := range m.Endpoints {
		ref := endpoint.CredentialRef
		if _, ok := out[ref]; ok {
			continue
		}
		if !idPattern.MatchString(ref) {
			return nil, invalid("credentials", "неверная ссылка")
		}
		f, e := confined(root, ref+".json")
		if e != nil {
			return nil, e
		}
		s, e := f.Stat()
		if e != nil || s.Mode().Perm()&0077 != 0 {
			_ = f.Close()
			return nil, invalid("credential "+ref, "файл должен иметь права 0600")
		}
		b, e := readFile(f, 8192)
		if e != nil {
			return nil, e
		}
		var c Credential
		// Never expose decoder errors, UUIDs or input values from the secret store.
		if e = strictJSON(b, &c); e != nil {
			return nil, invalid("credential "+ref, "неверная структура JSON")
		}
		if e = validateCredential(c); e != nil {
			return nil, invalid("credential "+ref, "неверные параметры VLESS Reality")
		}
		c.ServerName, _ = domain(c.ServerName)
		c.UUID = strings.ToLower(c.UUID)
		if c.ShortID != nil {
			v := strings.ToLower(*c.ShortID)
			c.ShortID = &v
		}
		out[ref] = c
	}
	return out, nil
}
func validateCredential(c Credential) error {
	pub, e := base64.RawURLEncoding.DecodeString(c.PublicKey)
	_, dnsErr := domain(c.ServerName)
	if c.SchemaVersion != 1 || !uuidPattern.MatchString(c.UUID) || strings.ReplaceAll(c.UUID, "-", "") == strings.Repeat("0", 32) || e != nil || len(pub) != 32 || dnsErr != nil || c.ShortID == nil || len(*c.ShortID) > 16 || len(*c.ShortID)%2 != 0 || c.Fingerprint != "chrome" || (c.Flow != "xtls-rprx-vision" && c.Flow != "none") || c.PacketEncoding != "xudp" {
		return fmt.Errorf("неверные credentials")
	}
	if _, e = hex.DecodeString(*c.ShortID); e != nil {
		return e
	}
	return nil
}

// Bundle writing is offline and create-only. It never replaces another bundle.
func WriteBundle(path string, files map[string][]byte) error {
	if path == "" {
		return invalid("output", "нужен новый каталог")
	}
	if e := os.Mkdir(path, 0700); e != nil {
		if os.IsExist(e) {
			return conflict("каталог результата уже существует")
		}
		return unavailable("не удалось создать каталог результата")
	}
	complete := false
	defer func() {
		if !complete {
			_ = os.RemoveAll(path)
		}
	}()
	// The caller's parent may be shared; every emitted descendant is private.
	names := make([]string, 0, len(files))
	for name := range files {
		if !safeRef(name) {
			return invalid("bundle", "небезопасное имя файла")
		}
		names = append(names, name)
	}
	slices.Sort(names)
	for _, name := range names {
		full := filepath.Join(path, name)
		if e := os.MkdirAll(filepath.Dir(full), 0700); e != nil {
			return unavailable("не удалось создать каталог bundle")
		}
		f, e := os.OpenFile(full, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
		if e != nil {
			return unavailable("не удалось создать файл bundle")
		}
		_, e = f.Write(files[name])
		if e == nil {
			e = f.Sync()
		}
		ce := f.Close()
		if e != nil || ce != nil {
			return unavailable("не удалось записать bundle")
		}
	}
	dir, e := os.Open(path)
	if e != nil {
		return unavailable("не удалось открыть bundle")
	}
	e = dir.Sync()
	_ = dir.Close()
	if e != nil {
		return unavailable("не удалось синхронизировать bundle")
	}
	complete = true
	return nil
}

// Entries returns an independent copy for offline profile editing.
func (p Prepared) Entries(id string) []string { return slices.Clone(p.snapshots[id].Entries) }

// Shared, bounded subset of Go RE2 and Mihomo regexp2. Accept a literal
// prefix, one opaque token, a numeric suffix and a fixed DNS zone. No free
// rule text, groups, backreferences, arbitrary repetitions or engine options.
var domainPattern = regexp.MustCompile(`^\^[a-z0-9-]+\\S\+-\\d\+(?:\\\.[a-z0-9-]+){2,}\$$`)

func NormalizeEntry(kind, line string) (string, error) {
	if strings.ContainsAny(line, "\r\n") {
		return "", invalid("list", "нужна одна запись")
	}
	line = strings.TrimSpace(line)
	if kind == "domain-regex" {
		if len(line) > 253 || !domainPattern.MatchString(line) {
			return "", invalid("list", "неподдержанный шаблон домена")
		}
		return line, nil
	}
	if kind == "domain-suffix" || kind == "domain-exact" {
		return domain(line)
	}
	if p, err := netip.ParsePrefix(line); kind == "ipv4-cidr" && err == nil && p.Addr().Is4() {
		return p.Masked().String(), nil
	}
	return "", invalid("list", "нужен IPv4 CIDR")
}
