package cli

import (
	"encoding/hex"
	"encoding/json"
	"io"
	"os"
	"warren/core/lab"
	"warren/core/routing"
)

type panelRequest struct {
	// uhttpd attaches this field after checking the session ACL. Never use
	// client-supplied metadata as authorization or echo it back in a reply.
	Session  string `json:"ubus_rpc_session"`
	Domain   string `json:"domain"`
	IP       string `json:"ip"`
	Sequence uint64 `json:"sequence"`
}

func decodePanel(method string, in io.Reader) (panelRequest, bool) {
	var req panelRequest
	raw, e := io.ReadAll(io.LimitReader(in, 1025))
	if e != nil || len(raw) > 1024 || routing.DecodeObject(raw, &req) != nil {
		return req, false
	}
	if req.Session != "" {
		if len(req.Session) != 32 {
			return panelRequest{}, false
		}
		if _, err := hex.DecodeString(req.Session); err != nil {
			return panelRequest{}, false
		}
		req.Session = ""
	}
	switch method {
	case "overview":
		return req, req == (panelRequest{})
	case "explain":
		return req, req.Sequence == 0 && (req.Domain != "" || req.IP != "") && len(req.Domain) <= 253 && len(req.IP) <= 15
	case "start":
		return req, req.Domain == "" && req.IP == "" && req.Sequence > 0
	}
	return req, false
}
func runPanel(args []string, w io.Writer) int {
	fail := func() int { _ = json.NewEncoder(w).Encode(map[string]bool{"unavailable": true}); return 0 }
	if len(args) != 1 {
		return fail()
	}
	if args[0] == "prepare" || args[0] == "commit" || args[0] == "entries" || args[0] == "progress" {
		req, ok := decodeEditor(args[0], os.Stdin)
		if !ok {
			return fail()
		}
		var out map[string]any
		var err error
		if args[0] == "progress" {
			out, err = lab.PanelProgress(req.Token)
		} else if args[0] == "entries" {
			out, err = lab.ReadPanelEntries(req.Sequence, req.ID, req.Offset)
		} else {
			out, err = lab.PanelEdit(req.Session, req.Payload, req.Token)
		}
		if err != nil {
			msg := "Не удалось подтвердить операцию. Обновите состояние Warren."
			if typed, ok := err.(*routing.Error); ok && typed.Code == 2 && len(typed.Message) < 300 {
				msg = typed.Message
			}
			out = map[string]any{"error": msg}
		}
		if json.NewEncoder(w).Encode(out) != nil {
			return 4
		}
		return 0
	}
	req, ok := decodePanel(args[0], os.Stdin)
	if !ok {
		return fail()
	}
	if args[0] == "overview" {
		if _, err := os.Lstat(lab.PersistentRoot); os.IsNotExist(err) {
			out, e := lab.SetupStatus()
			if e != nil {
				return fail()
			}
			if json.NewEncoder(w).Encode(out) != nil {
				return 4
			}
			return 0
		}
	}
	s, b, e := lab.OpenPersistent(lab.PersistentRoot)
	if e != nil {
		return fail()
	}
	var query *routing.Query
	if args[0] == "explain" {
		query = &routing.Query{Domain: req.Domain, Destination: req.IP}
	}
	if args[0] == "start" {
		out, err := b.LaunchFirst(s, req.Sequence)
		if err != nil || json.NewEncoder(w).Encode(out) != nil {
			return fail()
		}
		return 0
	}
	result, e := b.Panel(s, query)
	if e != nil {
		return fail()
	}
	if json.NewEncoder(w).Encode(result) != nil {
		return 4
	}
	return 0
}

type editorRequest struct {
	Session  string `json:"ubus_rpc_session"`
	Payload  string `json:"payload"`
	Token    string `json:"token"`
	Sequence uint64 `json:"sequence"`
	ID       string `json:"id"`
	Offset   int    `json:"offset"`
}

func decodeEditor(method string, in io.Reader) (editorRequest, bool) {
	var req editorRequest
	b, e := io.ReadAll(io.LimitReader(in, 57345))
	if e != nil || len(b) > 57344 || routing.DecodeObject(b, &req) != nil {
		return req, false
	}
	hexID := func(v string) bool { _, err := hex.DecodeString(v); return len(v) == 32 && err == nil }
	if !hexID(req.Session) || req.Session == "00000000000000000000000000000000" {
		return req, false
	}
	if method == "progress" {
		return req, hexID(req.Token) && req.Payload == "" && req.ID == "" && req.Sequence == 0 && req.Offset == 0
	}
	if method == "entries" {
		return req, req.Sequence > 0 && req.Offset >= 0 && len(req.ID) <= 63 && req.Token == "" && req.Payload == ""
	}
	return req, req.Sequence == 0 && req.Offset == 0 && req.ID == "" && len(req.Payload) > 0 && len(req.Payload) <= 24576 && ((method == "prepare" && req.Token == "") || (method == "commit" && hexID(req.Token)))
}
