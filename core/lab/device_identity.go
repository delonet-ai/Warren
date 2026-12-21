package lab

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"

	"warren/core/routing"
	"warren/core/state"
)

const hardwareSerial = "/sys/firmware/devicetree/base/serial-number"

// Hardware identity permits recovery before netifd has applied the WAN MAC.
// It is a local device binding, not cryptographic firmware attestation.
func hardwareIdentity(path string) (string, error) {
	b, e := os.ReadFile(path)
	if e != nil || len(b) > 256 {
		return "", failure(3, "стабильный идентификатор платы недоступен")
	}
	b = bytes.TrimSpace(bytes.TrimRight(b, "\x00"))
	if len(b) < 4 || bytes.ContainsRune(b, '\x00') {
		return "", failure(3, "стабильный идентификатор платы недоступен")
	}
	nonzero := false
	for _, c := range b {
		if c != '0' {
			nonzero = true
		}
		if c < 33 || c > 126 {
			return "", failure(3, "неверный идентификатор платы")
		}
	}
	if !nonzero {
		return "", failure(3, "пустой идентификатор платы")
	}
	return digest(append([]byte("warren-device-tree-serial-v1\x00"), b...)), nil
}

func matchHardware(b Binding, path string) error {
	actual, e := hardwareIdentity(path)
	if e != nil {
		return e
	}
	if actual != b.DeviceIdentity {
		return failure(3, "аппаратная привязка не совпадает с тестовым устройством")
	}
	return nil
}

func inspectBoundDevice(b Binding) error {
	if b.DeviceIdentity == "" {
		return inspectDevice(b.spec())
	}
	if e := checkRoot(); e != nil {
		return e
	}
	release, e := os.ReadFile("/etc/openwrt_release")
	if e != nil || !strings.Contains(string(release), "OpenWrt") {
		return failure(2, "runtime поддержан только на тестовом OpenWrt")
	}
	return matchHardware(b, hardwareSerial)
}

// PinDevice explicitly upgrades an existing binding while disabled and on its
// original live WAN MAC. The shared writer lock and CAS exclude concurrent apply.
func (p *PersistentBackend) PinDevice(s *state.Store, expected uint64) error {
	return p.pinDevice(s, expected, func(b Binding) (string, error) {
		if e := inspectDevice(b.spec()); e != nil {
			return "", e
		}
		return hardwareIdentity(hardwareSerial)
	})
}
func (p *PersistentBackend) pinDevice(s *state.Store, expected uint64, inspect func(Binding) (string, error)) error {
	return s.WithRecord(func(r state.Record) error {
		if r.Revision != expected || r.Enabled || r.Pending != nil {
			return failure(3, "аппаратная привязка требует актуальную revision и отключённую маршрутизацию")
		}
		path := filepath.Join(p.root, "platform.json")
		data, e := privateFile(path, 65536)
		if e != nil {
			return e
		}
		var b Binding
		if e = routing.DecodeObject(data, &b); e != nil {
			return failure(2, "повреждена привязка runtime")
		}
		if e = b.validate(); e != nil {
			return e
		}
		if b.Installation != r.Installation {
			return failure(3, "привязка принадлежит другому хранилищу")
		}
		identity, e := inspect(b)
		if e != nil {
			return e
		}
		if b.DeviceIdentity != "" && b.DeviceIdentity != identity {
			return failure(3, "замена аппаратной привязки запрещена")
		}
		b.DeviceIdentity = identity
		if e = b.validate(); e != nil {
			return e
		}
		if e = atomicPrivate(path, pretty(b)); e != nil {
			return e
		}
		p.binding = b
		return nil
	})
}
