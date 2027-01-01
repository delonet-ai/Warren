package lab

import (
	"context"
	"os"
	"os/exec"
	"strings"
	"time"
)

// Stock rockchip/armv8 profiles differ even though the SoC is identical.
// Do not silently bind the control plane to a LAN port on a rewired system.
func boardUplink(model, configured string) (string, error) {
	var name string
	switch strings.TrimSpace(model) {
	case "friendlyarm,nanopi-r5s":
		name = "eth0"
	case "friendlyarm,nanopi-r5c":
		name = "eth1"
	default:
		return "", panelError("Нужна поддерживаемая плата NanoPi R5S или R5C")
	}
	if strings.TrimSpace(configured) != name {
		return "", panelError("Проверьте назначение порта WAN в OpenWrt")
	}
	return name, nil
}

func setupUplink() (string, error) {
	model, err := os.ReadFile("/tmp/sysinfo/board_name")
	if err != nil {
		return "", panelError("Не удалось определить модель платы")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	cfg, err := exec.CommandContext(ctx, "/sbin/uci", "-q", "get", "network.wan.device").Output()
	if err != nil {
		return "", panelError("Не удалось определить порт WAN из UCI")
	}
	name, err := boardUplink(string(model), string(cfg))
	if err != nil {
		return "", err
	}
	if _, err = os.Lstat("/sys/class/net/" + name + "/master"); !os.IsNotExist(err) {
		return "", panelError("Порт WAN занят мостом")
	}
	return name, nil
}
