package lab

import (
	"encoding/json"
	"testing"
	"warren/core/routing"
)

func TestChatOnlyPersonalGeneralList(t *testing.T) {
	m := routing.Model{}
	c, e := chatChange(m, "general", 44, "add", "Example.org")
	if e != nil || c.Sequence != 44 || c.Lists[0].Operation != "create" || c.Lists[0].Phase != "normal" || c.Lists[0].Text != "example.org" {
		t.Fatal("wrong plan")
	}
	for _, domain := range []string{"*.org", "a.test\nb.test", "https://example.org", "127.0.0.1", "two words"} {
		if _, e = chatChange(m, "general", 44, "add", domain); e == nil {
			t.Fatal("unexpected domain")
		}
	}
	m.Lists = []routing.List{{ID: chatList, Kind: "domain-suffix", Owner: "user"}}
	m.Rules = []routing.Rule{{ListRef: chatList, Phase: "normal", Action: "route", GroupRef: "aitools"}}
	if _, e = chatChange(m, "general", 44, "remove", "example.org"); e == nil {
		t.Fatal("changed AI list")
	}
	m.Rules[0].GroupRef = "general"
	if _, e = chatChange(m, "general", 44, "remove", "example.org"); e != nil {
		t.Fatal(e)
	}
}

func TestChatTicketReadback(t *testing.T) {
	x := chatTicket{Token: "nonce", Payload: "reviewed"}
	b, _ := json.Marshal(x)
	var y chatTicket
	if routing.DecodeObject(b, &y) != nil || x != y {
		t.Fatal("invalid chat receipt")
	}
}
