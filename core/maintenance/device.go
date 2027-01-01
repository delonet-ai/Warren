package maintenance

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"syscall"
	"time"
	"warren/core/recovery"
)

func command(name string, args ...string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 6*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, name, args...)
	if name == corePath {
		cmd.Stdin = strings.NewReader("{}")
	}
	return cmd.Output()
}
func reloadACL() error {
	_ = os.Remove("/tmp/luci-indexcache")
	if _, e := command("/etc/init.d/rpcd", "reload"); e != nil {
		return e
	}
	for i := 0; i < 15; i++ {
		time.Sleep(200 * time.Millisecond)
		if b, e := command("/bin/ubus", "list", "warren2"); e == nil && strings.TrimSpace(string(b)) == "warren2" {
			return nil
		}
	}
	return errors.New("rpcd не зарегистрировал Warren после обновления прав LuCI")
}
func reload(line int) error {
	if line == 0 {
		if _, e := command("/sbin/uci", "-q", "revert", "podkop"); e != nil {
			if st, err := os.Stat("/tmp/.uci/podkop"); err == nil && st.Size() != 0 {
				return e
			}
		}
		ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
		defer cancel()
		return exec.CommandContext(ctx, podkopInit, "restart").Run()
	}
	os.Remove("/tmp/luci-indexcache")
	if line == 1 {
		return nil
	}
	_, e := command("/etc/init.d/warren-routing-core", "restart")
	return e
}
func healthy(line int) bool {
	if _, e := command("/etc/init.d/warren-maint", "running"); e != nil {
		return false
	}
	if line == 1 {
		if _, e := os.Stat("/tmp/warren-luci-job.pid"); e == nil {
			return false
		}
		_, e := command("/bin/sh", "-n", legacyPath)
		return e == nil
	}
	data, e := command(corePath, "panel", "overview")
	var o struct {
		Aligned bool
		Healthy bool `json:"runtime_healthy"`
		Pending bool
		Enabled bool
	}
	return e == nil && json.Unmarshal(data, &o) == nil && o.Aligned && !o.Pending && o.Healthy && o.Enabled
}
func Live(op, hash string) Result {
	b, e := os.ReadFile("/proc/sys/kernel/random/boot_id")
	t, err := os.ReadFile("/proc/uptime")
	if e != nil || err != nil || len(b) < 32 {
		return Result{Error: "недоступен таймер загрузки"}
	}
	sec, e := strconv.ParseInt(strings.SplitN(string(t), ".", 2)[0], 10, 64)
	if e != nil {
		return Result{Error: "ошибка таймера"}
	}
	return Device{root: "/", boot: string(b), now: sec, healthy: healthy, reload: reload, reloadACL: reloadACL}.Run(op, hash)
}

func lockWorker(f *os.File) error { return syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB) }
func saveLocal() (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Minute)
	defer cancel()
	cmd := exec.CommandContext(ctx, corePath, "backup-local")
	cmd.Env = append(os.Environ(), "WARREN_BACKUP_REASON=update")
	data, e := cmd.Output()
	name := strings.TrimSpace(string(data))
	if e != nil || !recovery.ValidName(name, "router") {
		return "", backupFailed
	}
	return name, nil
}
