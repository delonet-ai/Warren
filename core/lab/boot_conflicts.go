package lab

import (
	"os"
	"syscall"
)

// Only fixed resource names and classifications leave the validation API.
// File contents, configuration diffs and underlying OS errors stay private.
type bootConflict struct {
	Resource string `json:"resource"`
	Reason   string `json:"reason"`
	Message  string `json:"message"`
}

func ownedBootConflict(path, resource string, mode os.FileMode, optional bool, hashes ...string) *bootConflict {
	issue := func(reason, message string) *bootConflict { return &bootConflict{resource, reason, message} }
	st, e := os.Lstat(path)
	if os.IsNotExist(e) && optional {
		return nil
	}
	if e != nil {
		return issue("unavailable", "Файл защиты отсутствует или недоступен")
	}
	owner, ok := st.Sys().(*syscall.Stat_t)
	if !ok || owner.Uid != uint32(os.Geteuid()) || !st.Mode().IsRegular() || st.Mode().Perm() != mode || st.Mode()&(os.ModeSetuid|os.ModeSetgid|os.ModeSticky) != 0 {
		return issue("metadata-drift", "Изменены тип, владелец или права файла защиты")
	}
	b, e := ownedSystemRead(path, 2<<20)
	if e != nil {
		return issue("unavailable", "Файл защиты невозможно проверить")
	}
	for _, hash := range hashes {
		if digest(b) == hash {
			return nil
		}
	}
	return issue("content-drift", "Содержимое файла защиты изменено; требуется сверка")
}

// Restoring accepts both the installed bytes and their exact original version,
// plus an already removed include. This makes interrupted recovery resumable.
// guard.nft itself is never restored/deleted by disarm, so its damage must not
// prevent explicit recovery through the independently installed live Hold.
func (p *PersistentBackend) bootConflicts(r bootRecord, restoring bool) []bootConflict {
	issues := make([]bootConflict, 0)
	add := func(issue *bootConflict) {
		if issue != nil {
			issues = append(issues, *issue)
		}
	}
	sysctlHashes := []string{r.AfterSHA}
	patched, _ := patchedFirewall(r.FirewallBefore)
	firewallHashes := []string{digest(patched)}
	if restoring {
		sysctlHashes = append(sysctlHashes, digest([]byte(r.Before)))
		firewallHashes = append(firewallHashes, digest([]byte(r.FirewallBefore)))
	}
	add(ownedBootConflict(p.system("/etc/sysctl.conf"), "/etc/sysctl.conf", 0644, false, sysctlHashes...))
	add(ownedBootConflict(p.system(firewallInit), firewallInit, 0755, false, firewallHashes...))
	add(ownedBootConflict(p.system(bootInclude), bootInclude, 0600, restoring, digest(bootIncludeBytes())))
	if !restoring {
		add(ownedBootConflict(p.bootPath("guard.nft"), "boot/guard.nft", 0600, false, r.GuardSHA))
	}
	if e := p.checkBootPins(r); e != nil {
		issues = append(issues, bootConflict{"boot-components", "pin-drift", "Закреплённые компоненты загрузки изменены или недоступны"})
	}
	return issues
}

func bootConflictError(issues []bootConflict) error {
	if len(issues) == 0 {
		return nil
	}
	return failure(3, "конфликт boot-защиты: "+issues[0].Resource+" ("+issues[0].Reason+"); защита сохранена")
}
