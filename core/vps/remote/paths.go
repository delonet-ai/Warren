package remote

import (
	"regexp"
	"slices"
	"strings"

	"warren/core/lab"
)

var nodeIDPattern = regexp.MustCompile("^[a-z][a-z0-9-]{0,62}$")

// The SSH operation owns M and E. Direct, if selected, is an existing
// router credential. It is never copied into the operation journal.
type PathOrder struct {
	Order      []string `json:"order"`
	Direct     string   `json:"direct_id,omitempty"`
	AutoReturn bool     `json:"auto_return,omitempty"`
}

func ParsePaths(order, direct string, auto bool) (*PathOrder, error) {
	if order == "" && direct == "" && !auto {
		return nil, nil
	}
	p := &PathOrder{Order: strings.Split(order, ","), Direct: direct, AutoReturn: auto}
	if !p.valid() {
		return nil, errTarget
	}
	return p, nil
}
func (p *PathOrder) valid() bool {
	if p == nil {
		return true
	}
	if len(p.Order) > 3 || !slices.Contains(p.Order, "reverse") || p.AutoReturn && len(p.Order) < 2 {
		return false
	}
	for i, k := range p.Order {
		if !slices.Contains([]string{"direct", "hop", "reverse"}, k) || slices.Contains(p.Order[:i], k) {
			return false
		}
	}
	if slices.Contains(p.Order, "direct") {
		return nodeIDPattern.MatchString(p.Direct)
	}
	return p.Direct == ""
}

// An explicitly chosen Reverse must work even where M cannot dial E.
// Direct is checked separately from the two owned services. A silent
// Direct does not veto a proven Reverse. A contradictory IP always does.
func (h *hopController) checkPaths() (string, error) {
	p := &h.p
	cc, err := lab.HopProbe(p.routes().ReturnLink, p.ExitIP, func() error { return h.witness(3) })
	if err != nil {
		return "", err
	}
	if slices.Contains(p.Paths.Order, "hop") {
		country, err := lab.HopProbe(p.link(0), p.ExitIP, func() error { return h.witness(0) })
		if err != nil {
			return "", err
		}
		if cc != country {
			return "", errRole
		}
	}
	if p.Paths.Direct != "" {
		country, err := lab.HopDirectProbe(p.Base, p.Sequence, p.Paths.Direct, p.ExitIP)
		if err != nil {
			return "", err
		}
		if country != "" && cc != country {
			return "", errRole
		}
	}
	return cc, nil
}
