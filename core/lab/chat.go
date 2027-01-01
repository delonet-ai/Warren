package lab

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"warren/core/routing"
)

// The legacy bot can bind its first chat automatically. That binding alone
// never authorizes changes to Warren 2.0. Require an explicit owner file.
const chatOwner = "/etc/warren/telegram-chat"
const chatList = "chat-proxy"

var chatNumber = regexp.MustCompile(`^[1-9][0-9]{0,18}$`)
var chatDomain = regexp.MustCompile(`^([a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?[.])+[a-z]{2,63}$`)

type chatTicket struct {
	Token   string `json:"token"`
	Payload string `json:"payload"`
}

func chatChange(m routing.Model, group string, seq uint64, op, domain string) (PanelChange, error) {
	domain = strings.ToLower(domain)
	bad := panelError("Проверьте домен и назначение списка")
	if seq == 0 || group != "general" || len(domain) > 253 || !chatDomain.MatchString(domain) || op != "add" && op != "remove" {
		return PanelChange{}, bad
	}
	item := PanelList{ID: chatList, Operation: op, Text: domain}
	exists := false
	rules := 0
	for _, l := range m.Lists {
		if l.ID == chatList {
			if l.Kind != "domain-suffix" || l.Owner != "user" {
				return PanelChange{}, bad
			}
			exists = true
		}
	}
	for _, r := range m.Rules {
		if r.ListRef == chatList {
			if r.GroupRef != group || r.Action != "route" || r.Phase != "normal" || r.OverrideOf != nil {
				return PanelChange{}, bad
			}
			rules++
		}
	}
	if exists && rules != 1 || !exists && op != "add" {
		return PanelChange{}, bad
	}
	if !exists {
		item.Operation = "create"
		item.Kind = "domain-suffix"
		item.Phase = "normal"
	}
	return PanelChange{Sequence: seq, Lists: []PanelList{item}}, nil
}
func Chat(chat, cmd, arg string) (string, error) {
	owner, e := privateFile(chatOwner, 32)
	bad := panelError("Запрос отклонён")
	if e != nil || !chatNumber.MatchString(chat) || strings.TrimSpace(string(owner)) != chat {
		return "", bad
	}
	s, p, e := OpenPersistent(PersistentRoot)
	if e != nil {
		return "", bad
	}
	snap, e := s.Status()
	r := snap.Record
	if e != nil || r.Pending != nil || r.Active == "" || r.Active != r.Desired {
		return "", bad
	}
	if cmd == "/warren" && arg == "" {
		out, e := p.Panel(s, nil)
		if e != nil {
			return "", bad
		}
		return fmt.Sprintf("Warren 2.0 · ревизия %d\nМаршрутизация работает · %s", r.Revision, map[bool]string{true: "да", false: "нет"}[out["runtime_healthy"] == true]), nil
	}
	sum := sha256.Sum256([]byte("warren-chat/" + chat))
	session := hex.EncodeToString(sum[:16])
	path := filepath.Join(panelRuntime, "chat-"+session)
	if cmd == "/warren_apply" {
		var t chatTicket
		data, e := privateFile(path, 4096)
		if e != nil || routing.DecodeObject(data, &t) != nil || len(t.Token) != 32 || t.Token[:8] != arg || os.Remove(path) != nil {
			return "", bad
		}
		reply, e := PanelEdit(session, t.Payload, t.Token)
		if e != nil || reply["job"] == nil {
			return "", bad
		}
		return "Задача принята. Проверьте результат через /warren или LuCI.", nil
	}
	op := map[string]string{"/warren_add": "add", "/warren_remove": "remove"}[cmd]
	ed, e := openEditor(s, p, r)
	if e != nil {
		return "", bad
	}
	change, e := chatChange(ed.model, ed.binding.ProbeGroup, r.Sequence, op, arg)
	if e != nil {
		return "", bad
	}
	payload, _ := json.Marshal(change)
	reply, e := PanelEdit(session, string(payload), "")
	if e != nil {
		return "", bad
	}
	token, _ := reply["token"].(string)
	if len(token) != 32 || reply["apply"] != true {
		return "", bad
	}
	data, _ := json.Marshal(chatTicket{token, string(payload)})
	if atomicPrivate(path, data) != nil {
		return "", bad
	}
	verb := map[string]string{"add": "Добавить", "remove": "Убрать"}[op]
	return fmt.Sprintf("%s %s · список chat-proxy, общий пул. При применении соединения могут прерваться. Подтвердите за 5 минут\n/warren_apply %s", verb, arg, token[:8]), nil
}
