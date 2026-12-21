package lab

import (
	"testing"
	"warren/core/state"
)

func TestKernelOffloadBlocksAdmissionEvenWhenUCIDisabled(t *testing.T) {
	for _, kind := range []string{"present", "unknown"} {
		t.Run(kind, func(t *testing.T) {
			s, in, p, r := persistentFixture(t)
			if _, e := s.Stage(in); e != nil {
				t.Fatal(e)
			}
			r.kernelOffload = kind == "present"
			r.offloadInventoryError = kind == "unknown"
			before, e := s.Status()
			if e != nil {
				t.Fatal(e)
			}
			if e = state.NewCoordinator(s, admittedFake{p}).Apply(1); e == nil {
				t.Fatal("unsafe offload admission succeeded")
			}
			after, e := s.Status()
			if e != nil {
				t.Fatal(e)
			}
			if after.Record.Sequence != before.Record.Sequence || after.Record.Enabled || r.starts != 0 || r.table {
				t.Fatal("rejected admission changed journal/network")
			}
			status, e := p.RuntimeStatus(s)
			if e != nil {
				t.Fatal(e)
			}
			if status.(map[string]any)["kernel_flow_offload"] != kind {
				t.Fatal("offload inventory misreported")
			}
		})
	}
}
