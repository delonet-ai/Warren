package maintenance

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"os"
	"path/filepath"
)

const podkop = "/etc/config/podkop"
const podkopInit = "/etc/init.d/podkop"

func (d Device) canProtect() bool {
	if init, e := d.target(podkopInit); e != nil || init&0111 == 0 {
		return false
	}
	m, e := d.target(podkop)
	return e == nil && m != 0
}

func (d Device) protect(s state) (Result, error) {
	var out Result
	if !d.canProtect() || !d.healthy(1) {
		return out, conflict
	}
	if st, e := os.Stat(d.path("/tmp/.uci/podkop")); e == nil && st.Size() != 0 {
		return out, errors.New("сначала завершите несохранённые изменения Podkop")
	}
	data, e := d.read(podkop, 2<<20)
	if e != nil || len(data) == 0 {
		return out, bad
	}
	m, e := d.target(podkop)
	if e != nil {
		return out, bad
	}
	var id [32]byte
	if _, e = rand.Read(id[:]); e != nil {
		return out, e
	}
	s.Hash = hex.EncodeToString(id[:])
	s.Boot = d.boot
	s.Line = 1
	s.Guard = true
	s.Until = d.now + trialSeconds
	s.Trial = "Настройки Podkop"
	s.Backup = map[string]saved{podkop: {Data: data, Mode: m}}
	return Result{Hash: s.Hash, Trial: s.Trial, Seconds: trialSeconds, Guard: true}, d.save(s)
}

func (d Device) recoverPodkop(s state, boot bool) error {
	b := s.Backup[podkop]
	if s.Line != 1 || len(b.Data) == 0 || b.Mode == 0 || len(s.Backup) != 1 {
		return bad
	}
	path := d.path(podkop)
	parent := filepath.Dir(path)
	if real, e := filepath.EvalSymlinks(parent); e != nil || real != parent {
		return bad
	}
	if e := atomic(path, b.Data, b.Mode); e != nil {
		return e
	}
	if !boot {
		if e := d.reload(0); e != nil {
			return e
		}
	}
	return d.save(state{Current: s.Current, Number: s.Number})
}
