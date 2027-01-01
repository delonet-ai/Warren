package vivpn

import (
	"crypto/sha256"
	"fmt"
	"os"
	"path/filepath"
	"syscall"
	"time"
)

func disconnected(r response) bool { return r.State == "disconnected" && r.Result != "stop_failed" }

func networkReleased() bool {
	for _, path := range []string{"/sys/class/net/vivpn0", "/var/run/warren-vivpn-net"} {
		if _, err := os.Lstat(path); !os.IsNotExist(err) {
			return false
		}
	}
	return true
}

func BootSupported() bool {
	const path = "/etc/init.d/warren-vivpn-cisco"
	target, err := os.Readlink("/etc/rc.d/S96warren-vivpn-cisco")
	if err != nil || target != "../init.d/warren-vivpn-cisco" {
		return false
	}
	b, err := os.ReadFile(path)
	return err == nil && fmt.Sprintf("%x", sha256.Sum256(b)) == pins["warren-vivpn-cisco.init"]
}

func auto(dir string) bool {
	s, e := os.Lstat(filepath.Join(dir, "autostart"))
	return e == nil && s.IsDir() && s.Mode().Perm() == 0700 && int(s.Sys().(*syscall.Stat_t).Uid) == os.Geteuid()
}
func Auto() bool { return auto(root) }

func SetAuto(on bool) error {
	if !Owned() {
		return errUnavailable
	}
	return locked(root, func() error {
		path := filepath.Join(root, "autostart")
		if !on {
			return os.Remove(path)
		}
		if !BootSupported() || !Configured() {
			return errUnavailable
		}
		return os.Mkdir(path, 0700)
	})
}

// Reserve the only automatic attempt in volatile storage before any login.
// Even a lost response or a duplicate boot event cannot trigger a retry.
func restore(dir, run string, ready func() bool, login func() error, pause func() bool) error {
	for auto(dir) {
		if ready() {
			if err := os.Mkdir(filepath.Join(run, "boot-attempt"), 0700); err != nil {
				return errUnavailable
			}
			if !auto(dir) {
				return errUnavailable
			}
			return login()
		}
		if !pause() {
			break
		}
	}
	return errUnavailable
}

func Boot(profileReady func() bool) error {
	if !Owned() || !Configured() || !BootSupported() {
		return errUnavailable
	}
	deadline := time.Now().Add(4 * time.Minute)
	call := func(r request) response { return exchange(socket, r) }
	ready := func() bool {
		// OpenWrt's NTP hotplug creates this volatile file after a valid stratum.
		if _, err := os.Stat("/var/state/dnsmasqsec"); err != nil || !Backend() || !networkReleased() {
			return false
		}
		a, e := load(root)
		return e == nil && time.Now().Unix()/30 > a.Last && profileReady() && disconnected(call(request{Action: "status"}))
	}
	return restore(root, filepath.Dir(socket), ready, func() error {
		return connect(root, call, time.Now)
	}, func() bool { time.Sleep(3 * time.Second); return time.Now().Before(deadline) })
}
