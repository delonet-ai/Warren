package recovery

import (
	"net/netip"
	"os"
	"regexp"
	"strings"
	"syscall"
)

const LocalDir = "/etc/warren/archives"

type Share struct {
	Local    bool   `json:"local,omitempty"`
	Host     string `json:"host"`
	Folder   string `json:"folder"`
	User     string `json:"user"`
	Password string `json:"password"`
	Key      string `json:"key"`
}

var component = regexp.MustCompile(`^[\p{L}0-9_][\p{L}0-9_ .@-]{0,79}$`)

func (s Share) Valid() bool {
	if s.Local {
		return s.Host == "" && s.Folder == "" && s.User == "" && s.Password == "" && ValidKey(s.Key)
	}
	ip, e := netip.ParseAddr(s.Host)
	return e == nil && ip.Is4() && ip.IsPrivate() && component.MatchString(s.Folder) && component.MatchString(s.User) && len(s.Password) > 0 && len(s.Password) <= 256 && !strings.ContainsAny(s.Password, ",\x00\r\n") && ValidKey(s.Key)
}
func (s Share) With(fn func(Vault) error) error {
	if !s.Valid() {
		return ErrShare
	}
	if s.Local {
		return withLocal(LocalDir, s.Key, fn)
	}
	return mount(s, func(root string) error { return fn(Vault{root, s.Key}) })
}

// The path is fixed by Warren. SSH collectors only need the encrypted files,
// never the adjacent recovery configuration or the router's private keys.
func withLocal(dir, key string, fn func(Vault) error) error {
	if e := os.Mkdir(dir, 0700); e != nil && !os.IsExist(e) {
		return ErrShare
	}
	st, e := os.Lstat(dir)
	if e != nil || !st.IsDir() || st.Mode().Perm() != 0700 || int(st.Sys().(*syscall.Stat_t).Uid) != os.Geteuid() {
		return ErrShare
	}
	return fn(Vault{dir, key})
}
