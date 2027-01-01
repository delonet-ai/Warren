package remote

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"time"
	"warren/core/directory"
	"warren/core/lab"
	"warren/core/routing"
)

// A single fixed command on the already pinned entry. The catalog process
// runs without access to the owner's SSH keys or to Xray.
func manageGrant(h *hopController, op string) (string, error) {
	p := h.p
	if !p.Invited || p.Client == "" || !idPattern.MatchString(p.ID) || !h.m.dst.Managed || !eligibleNode(h.m.dst.Node) {
		return "", errTarget
	}
	a := directory.Admin{Action: op, ID: p.ID}
	if op != "withdraw" {
		if p.Phase != "active" || p.EntryIP != h.m.dst.Address {
			return "", errStale
		}
		a.Exits = []directory.Endpoint{{Name: p.Client, Link: p.link(0), Exit: p.ExitIP}}
	}
	header, _ := json.Marshal(a)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "/usr/bin/dbclient", "-T", "-o", "StrictHostKeyChecking=yes", "-o", "BatchMode=yes", "-o", "PasswordAuthentication=no", "-i", filepath.Join(h.m.home, "identity"), "root@"+p.EntryIP,
		"/usr/sbin/runuser -u warren-directory -- /usr/local/libexec/warren-directory manage")
	cmd.Dir = h.m.home
	cmd.Env = []string{"HOME=" + h.m.home, "PATH=/usr/bin:/bin"}
	cmd.Stdin = bytes.NewReader(header)
	raw, e := cmd.Output()
	var r struct {
		OK         bool
		Invitation string
	}
	if e != nil || len(raw) > 8192 || json.Unmarshal(raw, &r) != nil || !r.OK || (op == "issue") != (r.Invitation != "") {
		return "", directory.Denied
	}
	return r.Invitation, nil
}

type enrollment struct {
	Action string `json:"directory"`
	Code   string `json:"code,omitempty"`
	ID     string `json:"id,omitempty"`
}

const devices = "/etc/warren/enrollment"

func enroll(session, payload, token string) (obj, error) {
	var q enrollment
	if routing.DecodeObject([]byte(payload), &q) != nil || !(q.Action == "join" && len(q.Code) > 0 && len(q.Code) <= 4096 && q.ID == "" || q.Action == "refresh" && q.Code == "" && idPattern.MatchString(q.ID)) {
		return nil, errTarget
	}
	nonce, e := lab.ReviewService(session, token, []byte("directory-v1\n"+payload))
	if e != nil {
		return nil, e
	}
	if token == "" {
		return obj{"token": nonce}, nil
	}
	if !private("/etc/warren", true) {
		return nil, errStore
	}
	if e = os.Mkdir(devices, 0700); e != nil && !os.IsExist(e) || !private(devices, true) {
		return nil, errStore
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	var cat directory.Catalog
	if q.Action == "join" {
		cat, e = directory.Fetch(ctx, devices, q.Code)
	} else {
		cat, e = directory.Refresh(ctx, devices, q.ID)
	}
	if e != nil {
		return nil, directory.Denied
	}
	return obj{"directory": cat}, nil
}
