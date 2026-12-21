package cli

import (
	"strings"
	"testing"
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
		{"progress", head + `"token":"../task"}`, false},
		{"progress", head + `"token":"0123456789abcdef0123456789abcdef"}`, true},
	} {
		if _, ok := decodeEditor(c.op, strings.NewReader(c.body)); ok != c.ok {
			t.Fatal(c.op)
		}
	}
}
