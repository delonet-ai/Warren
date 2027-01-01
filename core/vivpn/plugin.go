// Package vivpn is an optional router-local client for the ViVPN Cisco service.
// The Cisco runtime owns the tunnel. Its private socket is never exposed to LAN.
package vivpn

import (
	"bytes"
	"crypto/hmac"
	"crypto/sha1"
	"encoding/base32"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"time"
	"warren/core/routing"
)

const (
	Tool   = "/usr/bin/vivpn"
	core   = "/usr/libexec/warren-core"
	root   = "/etc/warren/vivpn"
	socket = "/var/run/vivpn-cisco/ui.sock"
)

var errUnavailable = errors.New("ViVPN недоступен")

type account struct {
	Username string `json:"username"`
	Password string `json:"password"`
	Seed     string `json:"seed"`
	Last     int64  `json:"last,omitempty"`
}
type response struct {
	Result  string `json:"result"`
	State   string `json:"state"`
	Attempt string `json:"attempt"`
}
type request struct {
	Attempt  string `json:"attempt,omitempty"`
	Action   string `json:"action"`
	Username string `json:"username,omitempty"`
	Password string `json:"password,omitempty"`
	Code     string `json:"code,omitempty"`
}

func Owned() bool { dest, e := os.Readlink(Tool); return e == nil && dest == core }
func Install() error {
	if Owned() {
		return nil
	}
	if _, e := os.Lstat(Tool); !os.IsNotExist(e) {
		return errUnavailable
	}
	if err := ensureRoot(root); err != nil {
		return err
	}
	// The repository release already contains the exact plugin version.
	// Symlink creation is exclusive and never replaces a third-party tool.
	return os.Symlink(core, Tool)
}
func ensureRoot(dir string) error {
	if err := os.Mkdir(dir, 0700); err != nil && !os.IsExist(err) {
		return err
	}
	st, e := os.Lstat(dir)
	if e != nil || !st.IsDir() || st.Mode().Perm() != 0700 || int(st.Sys().(*syscall.Stat_t).Uid) != os.Geteuid() {
		return errUnavailable
	}
	return nil
}
func (a account) key() ([]byte, error) {
	if a.Username == "" || len(a.Username) > 256 || a.Password == "" || len(a.Password) > 512 || strings.ContainsAny(a.Username+a.Password, "\x00\r\n") || len(a.Seed) > 208 {
		return nil, errUnavailable
	}
	k, e := base32.StdEncoding.WithPadding(base32.NoPadding).DecodeString(strings.TrimRight(strings.ToUpper(a.Seed), "="))
	if e != nil || len(k) < 10 {
		return nil, errUnavailable
	}
	return k, nil
}
func (a account) save(dir string) error {
	if _, e := a.key(); e != nil {
		return e
	}
	f, e := os.CreateTemp(dir, ".account-")
	if e != nil {
		return e
	}
	defer os.Remove(f.Name())
	e = json.NewEncoder(f).Encode(a)
	if e == nil {
		e = f.Sync()
	}
	if x := f.Close(); e == nil {
		e = x
	}
	if e != nil {
		return e
	}
	if e = os.Rename(f.Name(), filepath.Join(dir, "account.json")); e != nil {
		return e
	}
	d, e := os.Open(dir)
	if e != nil {
		return e
	}
	defer d.Close()
	return d.Sync()
}

// ValidAccount checks a portable account without persisting it or attempting login.
func ValidAccount(b []byte) bool {
	var a account
	if len(b) > 4096 || routing.DecodeObject(b, &a) != nil {
		return false
	}
	_, e := a.key()
	return e == nil
}
func load(dir string) (a account, e error) {
	path := filepath.Join(dir, "account.json")
	st, e := os.Lstat(path)
	if e != nil || !st.Mode().IsRegular() || st.Mode().Perm() != 0600 || st.Size() > 4096 || int(st.Sys().(*syscall.Stat_t).Uid) != os.Geteuid() {
		return a, errUnavailable
	}
	b, e := os.ReadFile(path)
	if e != nil || routing.DecodeObject(b, &a) != nil {
		return a, errUnavailable
	}
	_, e = a.key()
	return a, e
}
func Configured() bool {
	if !Owned() {
		return false
	}
	_, e := load(root)
	return e == nil
}
func Backend() bool {
	st, e := os.Lstat(filepath.Dir(socket))
	if e != nil || !st.IsDir() || st.Mode().Perm() != 0700 || st.Sys().(*syscall.Stat_t).Uid != 0 {
		return false
	}
	s, e := os.Lstat(socket)
	return e == nil && s.Mode()&os.ModeSocket != 0 && s.Sys().(*syscall.Stat_t).Uid == 0
}
func exchange(path string, r request) response {
	c, e := net.DialTimeout("unix", path, time.Second)
	if e != nil {
		return response{}
	}
	defer c.Close()
	c.SetDeadline(time.Now().Add(10 * time.Second))
	if json.NewEncoder(c).Encode(r) != nil {
		return response{}
	}
	var reply response
	if json.NewDecoder(io.LimitReader(c, 2048)).Decode(&reply) != nil {
		return response{}
	}
	return reply
}
func code(key []byte, step int64) string {
	var buf [8]byte
	binary.BigEndian.PutUint64(buf[:], uint64(step))
	mac := hmac.New(sha1.New, key)
	mac.Write(buf[:])
	sum := mac.Sum(nil)
	n := sum[len(sum)-1] & 15
	return fmt.Sprintf("%06d", (binary.BigEndian.Uint32(sum[n:n+4])&0x7fffffff)%1000000)
}
func locked(dir string, fn func() error) error {
	if e := ensureRoot(dir); e != nil {
		return e
	}
	d, e := os.Open(dir)
	if e != nil {
		return e
	}
	defer d.Close()
	if syscall.Flock(int(d.Fd()), syscall.LOCK_EX|syscall.LOCK_NB) != nil {
		return errUnavailable
	}
	return fn()
}
func configure(dir string, raw []byte) error {
	var a account
	if len(raw) > 4096 || routing.DecodeObject(raw, &a) != nil || a.Last != 0 {
		return errUnavailable
	}
	a.Seed = strings.TrimSpace(a.Seed)
	return locked(dir, func() error {
		old, e := load(dir)
		if e == nil {
			a.Last = old.Last
		}
		return a.save(dir)
	})
}

// Ask Cisco for its second-factor prompt before generating the short-lived
// code. A cold LXC start may take longer than one TOTP period.
func connect(dir string, call func(request) response, now func() time.Time) error {
	return locked(dir, func() error {
		a, e := load(dir)
		if e != nil {
			return e
		}
		k, e := a.key()
		if e != nil || now().Unix()/30 <= a.Last || !disconnected(call(request{Action: "status"})) {
			return errUnavailable
		}
		attempt := call(request{Action: "start", Username: a.Username, Password: a.Password})
		if attempt.State != "connecting" || len(attempt.Attempt) != 32 {
			return errUnavailable
		}
		deadline := now().Add(100 * time.Second)
		for now().Before(deadline) {
			reply := call(request{Action: "status"})
			if reply.Attempt != attempt.Attempt {
				return errUnavailable
			}
			switch reply.State {
			case "connecting":
				time.Sleep(time.Second)
				continue
			case "otp":
				ts := now().Unix()
				if ts%30 >= 25 {
					time.Sleep(time.Second)
					continue
				}
				step := ts / 30
				if step <= a.Last {
					return errUnavailable
				}
				// Persist before submission, including when the reply is lost.
				a.Last = step
				if e = a.save(dir); e != nil {
					return e
				}
				ack := call(request{Action: "otp", Attempt: attempt.Attempt, Code: code(k, step)})
				if ack.State != "verifying" || ack.Attempt != attempt.Attempt {
					return errUnavailable
				}
				return nil
			default:
				return errUnavailable
			}
		}
		return errUnavailable
	})
}
func Run(args []string, in io.Reader, out io.Writer) int {
	if len(args) != 1 || !Owned() {
		return 2
	}
	switch args[0] {
	case "capabilities":
		fmt.Fprintln(out, "state-v1\nwarren-cisco-v1")
		return 0
	case "configure":
		raw, e := io.ReadAll(io.LimitReader(in, 4097))
		if e == nil && configure(root, bytes.TrimSpace(raw)) == nil {
			return 0
		}
		return 2
	}
	if !Backend() {
		return 4
	}
	switch args[0] {
	case "state":
		status := exchange(socket, request{Action: "status"})
		switch status.State {
		case "connected":
			fmt.Fprintln(out, "up")
			return 0
		case "disconnected":
			if status.Result == "stop_failed" || !networkReleased() {
				return 4
			}
			fmt.Fprintln(out, "down")
			return 0
		}
	case "up":
		if connect(root, func(r request) response { return exchange(socket, r) }, time.Now) == nil {
			return 0
		}
	case "down":
		if exchange(socket, request{Action: "stop"}).State == "disconnecting" {
			return 0
		}
	}
	return 4
}
