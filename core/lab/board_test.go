package lab

import "testing"

func TestBoardUplink(t *testing.T) {
	for _, x := range []struct {
		model, wan string
		ok         bool
	}{
		{"r5c", "eth1", true}, {"r5s", "eth0", true}, {"r5c", "eth0", false}, {"r5s", "eth1", false},
		{"r5c", "br-lan", false}, {"r5c", "", false}, {"r5s", "eth0.10", false}, {"unknown", "eth1", false},
	} {
		got, e := boardUplink("friendlyarm,nanopi-"+x.model+"\n", x.wan+"\n")
		if (e == nil) != x.ok || x.ok && got != x.wan {
			t.Errorf("%+v: %q %v", x, got, e)
		}
	}
}
