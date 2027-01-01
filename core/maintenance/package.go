// Package maintenance updates application files only. The SSH service, the
// installer itself, the routing configuration and the engine are out of scope.
package maintenance

import (
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

const MaxSize = 24 << 20
const corePath = "/usr/libexec/warren-core"
const legacyPath = "/root/warren/app/warren.sh"
const view = "/www/luci-static/resources/view/warren2."

var bad = errors.New("пакет не подходит или повреждён")
var safeID = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9._-]{0,49}$`)
var library = regexp.MustCompile(`^/usr/lib/warren/(lib|assets|payload)/[A-Za-z0-9][A-Za-z0-9._-]*$`)
var legacy = map[string]string{
	legacyPath: "warren.sh", "/usr/lib/warren/VERSION": "VERSION", "/usr/lib/warren/SUMS.txt": "SUMS.txt",
	"/usr/lib/lua/luci/controller/warren.lua": "luci-app-warren/luasrc/controller/warren.lua",
	"/usr/lib/lua/luci/view/warren/index.htm": "luci-app-warren/luasrc/view/warren/index.htm",
	"/usr/libexec/warren/warren-luci-run":     "luci-app-warren/root/usr/libexec/warren/warren-luci-run",
}

type Bundle struct {
	Line   int
	Build  string
	Number int64
	Files  map[string][]byte
	Engine string `json:",omitempty"`
}

func digest(b []byte) string { h := sha256.Sum256(b); return hex.EncodeToString(h[:]) }
func targets(line int) map[string]string {
	if line == 1 {
		return legacy
	}
	return map[string]string{corePath: "bin/warren-core", view + "js": "view.js", view + "css": "luci-app-warren2/panel.css", aclPath: "luci-app-warren2/acl.json"}
}
func validPath(line int, p string) bool {
	return (line == 1 || line == 2) && (targets(line)[p] != "" || line == 1 && library.MatchString(p))
}
func (b Bundle) valid() bool {
	if !safeID.MatchString(b.Build) || b.Number < 1 || len(b.Files) > 256 {
		return false
	}
	for p, data := range b.Files {
		if !validPath(b.Line, p) || len(data) == 0 {
			return false
		}
	}
	for p := range targets(b.Line) {
		// Packages issued before the ACL transition may be installed offline.
		if p == aclPath {
			if acl, present := b.Files[p]; present && !validACL(acl) {
				return false
			}
			continue
		}
		if len(b.Files[p]) == 0 {
			return false
		}
	}
	if b.Line == 2 {
		f := b.Files[corePath]
		// ELF64, little endian, AArch64.
		return len(f) > 64 && string(f[:6]) == "\x7fELF\x02\x01" && f[18] == 183 && f[19] == 0
	}
	return true
}
func Build(dir string, line int, label string, num int64, key []byte) ([]byte, error) {
	if len(key) != ed25519.SeedSize {
		return nil, bad
	}
	b := Bundle{Line: line, Build: label, Number: num, Files: map[string][]byte{}}
	if line == 2 && releaseTag.MatchString(label) {
		raw, e := os.ReadFile(filepath.Join(dir, "engine.sha256"))
		if e != nil {
			return nil, bad
		}
		b.Engine = strings.TrimSpace(string(raw))
		if !shaPattern.MatchString(b.Engine) {
			return nil, bad
		}
	}
	paths := map[string]string{}
	for p, s := range targets(line) {
		paths[p] = s
	}
	if line == 1 {
		for _, name := range []string{"lib", "assets", "payload"} {
			files, e := os.ReadDir(filepath.Join(dir, name))
			if e != nil {
				return nil, e
			}
			for _, f := range files {
				rel := name + "/" + f.Name()
				paths["/usr/lib/warren/"+rel] = rel
			}
		}
	}
	for p, s := range paths {
		f := filepath.Join(dir, s)
		if st, e := os.Lstat(f); e != nil || !st.Mode().IsRegular() {
			return nil, bad
		}
		d, e := os.ReadFile(f)
		if e != nil {
			return nil, e
		}
		b.Files[p] = d
	}
	if !b.valid() {
		return nil, bad
	}
	if line == 1 {
		sums := b.Files["/usr/lib/warren/SUMS.txt"]
		if !strings.Contains(string(b.Files["/usr/lib/warren/VERSION"]), "SUMS_SHA256="+digest(sums)) {
			return nil, bad
		}
		for p, s := range paths {
			if s != "SUMS.txt" && s != "VERSION" && !strings.Contains("\n"+string(sums), "\n"+digest(b.Files[p])+"  "+s+"\n") {
				return nil, bad
			}
		}
	}
	raw, e := json.Marshal(b)
	if e != nil || len(raw)+64 > MaxSize {
		return nil, bad
	}
	return append(ed25519.Sign(ed25519.NewKeyFromSeed(key), raw), raw...), nil
}
func verify(data, pub []byte) (Bundle, error) {
	var b Bundle
	if len(data) <= 64 || len(data) > MaxSize || len(pub) != 32 || !ed25519.Verify(pub, data[64:], data[:64]) || json.Unmarshal(data[64:], &b) != nil || !b.valid() {
		return Bundle{}, bad
	}
	return b, nil
}
