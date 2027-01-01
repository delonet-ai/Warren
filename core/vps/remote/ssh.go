// Package remote implements the explicit, single-host VPS scope.
// Offline inventory, routing and LuCI cannot initiate a remote action.
package remote

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/netip"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"syscall"
	"time"

	"warren/core/routing"
)

const (
	helperPin = "559c75ba3b76b2696d3a59b30f47078fc39d281de51815b69dd931b6fbf5de21"
	unitPin   = "f1c55e35c4e4f283d9243715222c3fa7226250b2007385361d3ebd9ea1d00ce4"
	maxReply  = 18 << 20
)

var archives = map[string]string{
	"x86_64":  "97f20fed49750c24fc389c2946549ba2a374907e07e9adb2ce75799dd80088d9",
	"aarch64": "fdffb733313d784afea143e6bd3fd6ad7d521fb337e966a0e042bb823172309e",
}

type target struct {
	Node    string `json:"node_id"`
	Address string `json:"address"`
	Pin     string `json:"host_key"`
	Managed bool   `json:"managed"`
}
type request struct {
	Op      string `json:"op"`
	Node    string `json:"node"`
	Owner   string `json:"owner"`
	Old     int    `json:"old"`
	Port    int    `json:"port"`
	Resume  bool   `json:"resume"`
	Arch    string `json:"arch"`
	OS      string `json:"os"`
	Release string `json:"release"`
	Unit    []byte `json:"unit"`
	Restore []byte `json:"restore,omitempty"`
}
type reply struct {
	Facts Facts             `json:"facts"`
	Files map[string][]byte `json:"files"`
	Error string            `json:"error"`
}
type transport struct {
	home         string
	dst          target
	helper, unit []byte
	binding      string
}

func digest(b []byte) string {
	h := sha256.Sum256(b)
	return hex.EncodeToString(h[:])
}
func private(path string, dir bool) bool {
	s, e := os.Lstat(path)
	if e != nil || s.Mode().Perm()&0077 != 0 || int(s.Sys().(*syscall.Stat_t).Uid) != os.Geteuid() {
		return false
	}
	if dir {
		return s.IsDir()
	}
	return s.Mode().IsRegular() && s.Sys().(*syscall.Stat_t).Nlink == 1
}
func read(path string, limit int64) ([]byte, error) {
	if !private(path, false) {
		return nil, errStore
	}
	f, e := os.Open(path)
	if e != nil {
		return nil, errStore
	}
	defer f.Close()
	data, e := io.ReadAll(io.LimitReader(f, limit+1))
	if e != nil || int64(len(data)) > limit || len(data) == 0 {
		return nil, errStore
	}
	return data, nil
}
func pinned(home, name, pin string, limit int64) ([]byte, error) {
	b, e := read(filepath.Join(home, name), limit)
	if e != nil || pin == "" || digest(b) != pin {
		return nil, errArtifact
	}
	return b, nil
}
func (s *transport) load() error {
	b, e := read(filepath.Join(s.home, "target.json"), 4096)
	if e != nil || routing.DecodeObject(b, &s.dst) != nil || !regexp.MustCompile("^[a-z][a-z0-9-]{0,62}$").MatchString(s.dst.Node) {
		return errTarget
	}
	ip, e := netip.ParseAddr(s.dst.Address)
	if e != nil || !ip.Is4() || !ip.IsGlobalUnicast() {
		return errTarget
	}
	ssh := filepath.Join(s.home, ".ssh")
	if !private(ssh, true) {
		return errStore
	}
	hosts, e := read(filepath.Join(ssh, "known_hosts"), 1024)
	fields := strings.Split(strings.TrimSuffix(string(hosts), "\n"), " ")
	if e != nil || len(fields) != 3 || fields[0] != s.dst.Address || fields[1] != "ssh-ed25519" {
		return errTarget
	}
	key, e := base64.StdEncoding.DecodeString(fields[2])
	h := sha256.Sum256(key)
	if e != nil || len(key) != 51 || !bytes.HasPrefix(key, []byte("\x00\x00\x00\x0bssh-ed25519\x00\x00\x00\x20")) || base64.StdEncoding.EncodeToString(key) != fields[2] || "SHA256:"+base64.RawStdEncoding.EncodeToString(h[:]) != s.dst.Pin {
		return errTarget
	}
	identity, e := read(filepath.Join(s.home, "identity"), 32768)
	if e != nil {
		return e
	}
	s.binding = digest([]byte(digest(b) + digest(identity) + helperPin + unitPin))
	if s.helper, e = pinned(s.home, "warren-vps.py", helperPin, 64<<10); e != nil {
		return e
	}
	s.unit, e = pinned(s.home, "warren-xray.service", unitPin, 4096)
	return e
}
func (s *transport) archive(arch string) ([]byte, error) {
	return pinned(s.home, "xray.zip", archives[arch], 64<<20)
}
func (s *transport) call(q request, archive []byte) (reply, error) {
	// A long backup may have overlapped a local edit outside the controller.
	// Re-check the credential, target, host key and payloads before writing.
	if q.Op == "change" {
		fresh := transport{home: s.home}
		if err := fresh.load(); err != nil {
			return reply{}, err
		}
		if fresh.binding != s.binding || !fresh.dst.Managed {
			return reply{}, errStale
		}
	}
	q.Unit = s.unit
	header, _ := json.Marshal(q)
	data, err := s.exchange(s.helper, header, archive)
	if err != nil {
		return reply{}, err
	}
	var r reply
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if dec.Decode(&r) != nil || dec.Decode(new(any)) != io.EOF {
		return reply{}, errSSH
	}
	switch r.Error {
	case "":
	case "artifact":
		return reply{}, errArtifact
	case "conflict", "port", "resources":
		return reply{}, errConflict
	case "bad_backup", "unsafe_file", "too_large":
		return reply{}, errBackup
	default:
		return reply{}, errHost
	}
	if !r.Facts.valid() || r.Files == nil || q.Op != "backup" && len(r.Files) > 0 {
		return reply{}, errSSH
	}
	return r, nil
}

func (s *transport) exchange(helper, header, archive []byte) ([]byte, error) {
	// Large pinned uploads can take several minutes on a slow WAN.
	// Do not extend the deadline of probes or ordinary control requests.
	budget := 2 * time.Minute
	if len(archive) > 0 {
		budget = 7 * time.Minute
	}
	ctx, cancel := context.WithTimeout(context.Background(), budget)
	defer cancel()
	// Only the pinned program is shell-quoted. The protocol and archive use stdin.
	program := "/usr/bin/python3 -I -c '" + strings.ReplaceAll(string(helper), "'", "'\"'\"'") + "'"
	cmd := exec.CommandContext(ctx, "/usr/bin/dbclient", "-T", "-o", "StrictHostKeyChecking=yes", "-o", "BatchMode=yes", "-o", "PasswordAuthentication=no", "-i", filepath.Join(s.home, "identity"), "-M", strconv.Itoa(int(budget.Seconds())-5), "root@"+s.dst.Address, program)
	cmd.Dir = s.home
	cmd.Env = []string{"HOME=" + s.home, "PATH=/usr/bin:/bin"}
	cmd.Stdin = io.MultiReader(bytes.NewReader(append(header, '\n')), bytes.NewReader(archive))
	pipe, e := cmd.StdoutPipe()
	if e != nil || cmd.Start() != nil {
		return nil, errSSH
	}
	data, e := io.ReadAll(io.LimitReader(pipe, maxReply+1))
	if e != nil || len(data) > maxReply {
		cancel()
	}
	if cmd.Wait() != nil || e != nil || len(data) > maxReply {
		return nil, errSSH
	}

	return data, nil
}
