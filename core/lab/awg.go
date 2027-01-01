package lab

import (
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"warren/core/routing"
)

// Refuse to grant a new split on old workspaces or partial engine starts.
// Test actual bound sockets of the procd instance, not just config text.
func AWGAvailable(lan string) bool {
	s, p, e := OpenPersistent(PersistentRoot)
	if e != nil || p.binding.LANIP != lan || p.binding.ProbeGroup != "general" {
		return false
	}
	snap, e := s.Status()
	if e != nil || !snap.Record.Enabled || snap.Record.Protection != "active" || snap.Record.Pending != nil {
		return false
	}
	x, e := p.engineInstance()
	if e != nil || x == nil || !x.Running || filepath.Base(x.Command[2]) != snap.Record.Active {
		return false
	}
	dir := "/proc/" + strconv.Itoa(x.PID) + "/fd"
	fds, e := os.ReadDir(dir)
	if e != nil {
		return false
	}
	owns := map[string]bool{}
	for _, fd := range fds {
		if link, e := os.Readlink(filepath.Join(dir, fd.Name())); e == nil && strings.HasPrefix(link, "socket:[") {
			owns[link] = true
		}
	}
	for _, net := range []string{"tcp", "udp"} {
		b, e := os.ReadFile("/proc/net/" + net)
		if e != nil || !hasAWGSockets(string(b), net, owns) {
			return false
		}
	}
	return true
}
func hasAWGSockets(table, network string, owns map[string]bool) bool {
	want := map[string]bool{}
	for _, port := range []int{routing.AWGSplitPort, routing.AWGGeneralPort, routing.AWGListedPort} {
		want[fmt.Sprintf("0100007F:%04X", port)] = true
	}
	for _, line := range strings.Split(table, "\n") {
		cols := strings.Fields(line)
		if len(cols) < 10 || !want[cols[1]] || cols[2] != "00000000:0000" || network == "tcp" && cols[3] != "0A" {
			continue
		}
		if !owns["socket:["+cols[9]+"]"] {
			return false
		}
		delete(want, cols[1])
	}
	return len(want) == 0
}
