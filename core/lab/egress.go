package lab

import (
	"path/filepath"
	"warren/core/routing"
	"warren/core/state"
)

// The physical binding, LAN scope and primary group never change in the UI.
type exitPolicy struct {
	General  []string `json:"general"`
	AI       []string `json:"ai,omitempty"`
	Priority string   `json:"priority,omitempty"`
}

func (p *PersistentBackend) forGeneration(id string) (*PersistentBackend, error) {
	if id == "" {
		return p, nil
	}
	data, e := state.ExitPolicy(p.root, id, p.binding.Installation)
	if e != nil || data == nil {
		return p, e
	}
	var x exitPolicy
	if routing.DecodeObject(data, &x) != nil {
		return nil, failure(2, "неверная политика выходов")
	}
	scoped := *p
	b := &scoped.binding
	b.ExpectedIPv4, b.ExpectedIPv4s = "", x.General
	b.PriorityGroup, b.PriorityIPv4s = x.Priority, x.AI
	if e = b.validate(); e != nil {
		return nil, e
	}
	return &scoped, nil
}

func (p *PersistentBackend) runningPolicy() (*PersistentBackend, error) {
	x, e := p.engineInstance()
	if e != nil || x == nil || !x.Running {
		return nil, failure(4, "движок недоступен")
	}
	return p.forGeneration(filepath.Base(x.Command[2]))
}
