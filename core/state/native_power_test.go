package state_test

import (
	"encoding/json"
	"fmt"
	"os"
	"slices"
	"testing"
	"time"

	"warren/core/lab"
	"warren/core/state"
)

// Lab only: the host chooses the interruption after observing CUT_READY.
// A software reset is not evidence of a physical power cut.
func TestW3NativePowerBoundary(t *testing.T) {
	step := os.Getenv("WARREN_W3_PHYSICAL_BOUNDARY")
	if step == "" {
		t.Skip("ручная аппаратная проверка; по умолчанию не запускается")
	}
	phase := os.Getenv("WARREN_W3_PHYSICAL_PHASE")
	operation := os.Getenv("WARREN_W3_PHYSICAL_OPERATION")
	if !slices.Contains([]string{"created", "written", "file-synced", "closed", "renamed", "directory-synced"}, step) {
		t.Fatal("неверная граница записи")
	}
	phases := map[string][]string{
		"apply":    {"prepared", "guarded", "switching", "verifying", "committed"},
		"rollback": {"rolling_back", "rolled_back"},
		"recover":  {"recovering", "recovered"},
	}
	if !slices.Contains(phases[operation], phase) {
		t.Fatal("неверная операция/фаза")
	}
	s, b, e := lab.OpenPersistent(lab.PersistentRoot)
	if e != nil {
		t.Fatal(e)
	}
	status, e := b.RuntimeStatus(s)
	if e != nil {
		t.Fatal(e)
	}
	d := status.(map[string]any)
	fromHold := os.Getenv("WARREN_W3_RECOVER_FROM_HOLD") == "1"
	if fromHold && (operation != "recover" || d["guard_present"] != true || d["forwarding_fallback_closed"] != true || d["capture_present"] != false) {
		t.Fatal("для восстановления из hold нужны закрытый forwarding и guard без capture")
	}
	if d["device_identity_mode"] != "hardware-pinned" || d["boot_protection_valid"] != true || d["engine_ready"] != true || (!fromHold && d["capture_present"] != true) {
		t.Fatal("нужен подтверждённый active runtime с аппаратной привязкой и boot-защитой")
	}
	snap, e := s.Status()
	if e != nil {
		t.Fatal(e)
	}
	r := snap.Record
	if !r.Enabled || r.Protection != "active" || r.Pending != nil || r.Active == "" || (operation != "recover" && r.Active == r.Desired) || (fromHold && r.Active != r.Desired) {
		t.Fatal("нужно отдельное staged поколение и отсутствие pending")
	}
	if e = b.CheckExit(); e != nil {
		t.Fatal("не подтверждён исходный выход", e)
	}
	state.ObserveWritesForNativeTest(s, func(at string, next state.Record) error {
		actual := ""
		if next.Pending != nil {
			actual = next.Pending.Phase
		} else if next.Last != nil {
			actual = next.Last.Result
		}
		if at == step && actual == phase {
			var id string
			if next.Pending != nil {
				id = next.Pending.ID
			} else {
				id = next.Last.ID
			}
			metadata, _ := json.Marshal(map[string]any{"event": "CUT_READY", "operation": operation, "operation_id": id, "phase": phase, "boundary": step, "sequence": next.Sequence, "revision": next.Revision})
			fmt.Println(string(metadata))
			// Only stdout (SSH) after the boundary: do not sync a marker on the tested
			// ext4 device and accidentally flush the write whose durability is measured.
			for {
				time.Sleep(time.Hour)
			}
		}
		return nil
	})
	c := state.NewCoordinator(s, b)
	if operation == "recover" {
		e = c.Recover(r.Revision)
	} else {
		e = c.Apply(r.Revision)
	}
	t.Fatal("граница отключения не достигнута", e)
}
