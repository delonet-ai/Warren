package cli

import (
	"errors"
	"strings"
	"testing"
	"warren/core/lab"
	"warren/core/routing"
)

func TestPanelClosedRequest(t *testing.T) {
	for _, c := range []struct {
		method, body string
		ok           bool
	}{
		{"overview", "{}", true},
		{"overview", `{"ubus_rpc_session":"00000000000000000000000000000000"}`, true},
		{"explain", `{"domain":"chatgpt.com","ip":"","ubus_rpc_session":"0123456789abcdef0123456789abcdef"}`, true},
		{"overview", `{"ubus_rpc_session":"invalid"}`, false}, {"start", `{"sequence":1}`, true}, {"start", `{}`, false},
		{"overview", `{"root":"/etc"}`, false}, {"explain", `{"domain":"x.test","ip":""}`, true},
		{"explain", `{"domain":"a","domain":"b"}`, false}, {"apply", "{}", false}, {"overview", strings.Repeat(" ", 1024) + "{}", false},
	} {
		if _, ok := decodePanel(c.method, strings.NewReader(c.body)); ok != c.ok {
			t.Fatal(c.method)
		}
	}
}

func TestPanelWritesAreBounded(t *testing.T) {
	head := `{"ubus_rpc_session":"0123456789abcdef0123456789abcdef",`
	for _, c := range []struct {
		op, body string
		ok       bool
	}{
		{"prepare", head + `"payload":"{}"}`, true},
		{"prepare", `{"payload":"{}"}`, false},
		{"prepare", head + `"payload":"` + strings.Repeat("x", 24577) + `"}`, false},
		{"prepare", head + `"payload":"{}","path":"/tmp"}`, false},
		{"commit", head + `"payload":"{}"}`, false},
		{"commit", head + `"payload":"{}","token":"0123456789abcdef0123456789abcdef"}`, true},
		{"entries", head + `"id":"main","sequence":1,"offset":-1}`, false},
		{"entries", head + `"id":"main","sequence":2,"offset":0}`, true},
		{"entries", head + `"id":"main","sequence":2,"offset":0,"filter":"site","other":"direct"}`, true},
		{"entries", head + `"id":"","sequence":2,"offset":0,"filter":"site"}`, false},
		{"prepare", head + `"payload":"{}","other":"main"}`, false},
		{"progress", head + `"token":"../task"}`, false},
		{"progress", head + `"token":"0123456789abcdef0123456789abcdef"}`, true},
	} {
		if _, ok := decodeEditor(c.op, strings.NewReader(c.body)); ok != c.ok {
			t.Fatal(c.op)
		}
	}
}

func TestPanelConflictResponses(t *testing.T) {
	for _, service := range []bool{true, false} {
		for cause, code := range map[error]string{lab.ErrPanelState: "stale_state", lab.ErrPanelReview: "stale_review"} {
			r := panelFailure(cause, service)
			if len(r) != 2 || r["code"] != code || r["error"] == "" {
				t.Fatal(r)
			}
		}
		for _, cause := range []error{errors.New("private details"), &routing.Error{Code: 4, Message: "private details"}} {
			r := panelFailure(cause, service)
			if len(r) != 1 || r["error"] == nil || r["error"] == "private details" {
				t.Fatal("unexpected disclosure or retry classification")
			}
		}
	}
}
