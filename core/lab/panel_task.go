package lab

import (
	"crypto/rand"
	"encoding/hex"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"syscall"
	"warren/core/state"
)

// DNS and egress checks, especially rollback, can outlast rpcd's request.
// Keep inputs on the router. The child only receives the sequence, generation
// and a random operation ID. A disconnect never resubmits an apply.
const panelRuntime = "/tmp/warren-panel-reviews"

func panelTicket(id string) string {
	if _, err := hex.DecodeString(id); err != nil || len(id) != 32 {
		return ""
	}
	return filepath.Join(panelRuntime, "op-"+id)
}
func panelLaunch(seq uint64, id string, initial bool) (map[string]any, error) {
	if err := os.Mkdir(panelRuntime, 0700); err != nil && !os.IsExist(err) {
		return nil, err
	}
	if err := privateDir(panelRuntime); err != nil {
		return nil, err
	}
	var nonce [16]byte
	if _, e := rand.Read(nonce[:]); e != nil {
		return nil, e
	}
	job := hex.EncodeToString(nonce[:])
	path := panelTicket(job)
	if e := atomicPrivate(path, []byte("running")); e != nil {
		return nil, e
	}
	cmd := exec.Command("/usr/libexec/warren-core", "panel-worker", job, strconv.FormatUint(seq, 10), id, strconv.FormatBool(initial))
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if e := cmd.Start(); e != nil {
		_ = os.Remove(path)
		return nil, e
	}
	_ = cmd.Process.Release()
	return map[string]any{"job": job}, nil
}
func (p *PersistentBackend) LaunchFirst(s *state.Store, seq uint64) (map[string]any, error) {
	snap, e := s.Status()
	if e != nil || !canStartPanel(snap.Record, p.binding) || seq == 0 || seq != snap.Record.Sequence {
		return nil, panelError("Обновите состояние перед запуском")
	}
	return panelLaunch(seq, snap.Record.Desired, true)
}

func PanelProgress(job string) (map[string]any, error) {
	path := panelTicket(job)
	if path == "" || privateDir(panelRuntime) != nil {
		return nil, panelError("Неизвестная операция")
	}
	data, e := privateFile(path, 32)
	if e != nil {
		return nil, e
	}
	result := string(data)
	if result != "running" {
		_ = os.Remove(path)
	}
	return map[string]any{"result": result}, nil
}
func PanelWorker(args []string) error {
	bad := panelError("Неверная операция")
	if len(args) != 4 {
		return bad
	}
	path := panelTicket(args[0])
	seq, e := strconv.ParseUint(args[1], 10, 64)
	initial, f := strconv.ParseBool(args[3])
	if path == "" || privateDir(panelRuntime) != nil || e != nil || f != nil || seq == 0 {
		return bad
	}
	data, e := privateFile(path, 32)
	if e != nil || string(data) != "running" {
		return bad
	}
	result := "failed"
	defer func() { _ = atomicPrivate(path, []byte(result)) }()
	s, p, e := OpenPersistent(PersistentRoot)
	if e != nil {
		return e
	}
	snap, e := s.Status()
	r := snap.Record
	if e != nil || r.Sequence != seq || r.Desired != args[2] || !editable(r, p.binding) {
		return bad
	}
	if initial {
		e = p.StartPanel(s, seq)
	} else if r.Active != "" && r.Active != r.Desired {
		e = state.NewCoordinator(s, p).ApplyReviewed(r.Revision, seq, r.Desired)
	} else {
		return bad
	}
	if e == nil {
		result = "done"
	}
	return e
}
