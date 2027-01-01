package lab

import (
	"bufio"
	"encoding/json"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"time"

	"warren/core/routing"
)

// A grant cannot rely on the event loop that issued it. A second copy of
// the installed core watches the pipe and a monotonic deadline. It can only
// close the original selector. No token, endpoint IP or credential on argv.
type guardRequest struct {
	Generation string        `json:"generation"`
	Group      string        `json:"group"`
	PID        int           `json:"pid"`
	TTL        time.Duration `json:"ttl"`
}
type geoGuard struct {
	pipe io.WriteCloser
	done chan struct{}
}

func (s *geoState) armGuard(g groupGate) error {
	errGuard := failure(5, "не удалось запустить контроль срока исключения")
	exe, e := os.Executable()
	if e != nil {
		return errGuard
	}
	cmd := exec.Command(exe, "runtime", "geo-guard", "--root", PersistentRoot)
	input, e := cmd.StdinPipe()
	if e != nil {
		return errGuard
	}
	ready, e := cmd.StdoutPipe()
	if e != nil {
		input.Close()
		return errGuard
	}
	if cmd.Start() != nil {
		return errGuard
	}
	// Allow for startup and IPC. The child may expire slightly before the loop.
	req := guardRequest{s.generation, g.id, s.pid, time.Until(s.lease.Until) - 2*time.Second}
	ack := make(chan bool, 1)
	go func() {
		var b [1]byte
		_, e := io.ReadFull(ready, b[:])
		ack <- e == nil && b[0] == 'R'
	}()
	ok := false
	if json.NewEncoder(input).Encode(req) == nil {
		select {
		case ok = <-ack:
		case <-time.After(2 * time.Second):
		}
	}
	if !ok {
		input.Close()
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
		return errGuard
	}
	guard := &geoGuard{input, make(chan struct{})}
	go func() { _ = cmd.Wait(); close(guard.done) }()
	s.guard = guard
	return nil
}
func (s *geoState) stopGuard(closed bool) {
	if s == nil || s.guard == nil {
		return
	}
	if closed {
		_, _ = s.guard.pipe.Write([]byte{'D'})
	}
	_ = s.guard.pipe.Close()
	s.guard = nil
}
func (s *geoState) guardLost() bool {
	if s.guard == nil {
		return false
	}
	select {
	case <-s.guard.done:
		return true
	default:
		return false
	}
}

func guardExpired(input io.Reader, ttl time.Duration) bool {
	timer := time.NewTimer(ttl)
	defer timer.Stop()
	done := make(chan bool, 1)
	go func() {
		var b [1]byte
		_, e := io.ReadFull(input, b[:])
		done <- e != nil || b[0] != 'D'
	}()
	select {
	case expire := <-done:
		return expire
	case <-timer.C:
		return true
	}
}

func (p *PersistentBackend) GeoGuard(input io.Reader, output io.Writer) error {
	start := time.Now()
	reader := bufio.NewReaderSize(input, 1024)
	data, e := reader.ReadSlice('\n')
	var req guardRequest
	invalid := failure(2, "неверное поручение на отзыв")
	if e != nil || routing.DecodeObject(data, &req) != nil || !tokenPattern.MatchString(req.Generation) || req.PID <= 1 || req.TTL <= 0 || req.TTL > time.Hour || p.generationPID(req.Generation) != req.PID {
		return invalid
	}
	scoped, e := p.forGeneration(req.Generation)
	if e != nil {
		return invalid
	}
	for _, g := range scoped.gates() {
		if g.id != req.Group || g.geo == nil {
			continue
		}
		home := filepath.Join(p.work, req.Generation)
		socket := filepath.Join(home, "run/controller.sock")
		original, e := os.Stat(socket)
		if e != nil || original.Mode()&os.ModeSocket == 0 {
			return invalid
		}
		if _, e = output.Write([]byte{'R'}); e != nil {
			return invalid
		}
		if !guardExpired(reader, req.TTL-time.Since(start)) {
			return nil
		}
		current, e := os.Stat(socket)
		if e == nil && !os.SameFile(original, current) {
			return nil
		}
		if e != nil || g.set(home, false) != nil {
			if p.generationPID(req.Generation) == req.PID {
				return p.Hold()
			}
		}
		return nil
	}
	return invalid
}
