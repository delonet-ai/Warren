package lab

import (
	"strings"
	"testing"
)

func TestAWGSockets(t *testing.T) {
	line := "0: 0100007F:4093 00000000:0000 0A a b c d e 42\n"
	table := line + strings.Replace(line, "4093", "4094", 1) + strings.Replace(line, "4093", "4095", 1)
	own := map[string]bool{"socket:[42]": true}
	if !hasAWGSockets(table, "tcp", own) || hasAWGSockets(line, "tcp", own) || hasAWGSockets(table, "tcp", nil) || hasAWGSockets(strings.Replace(table, "0100007F", "00000000", 1), "tcp", own) || hasAWGSockets(strings.Replace(table, "0A", "01", 1), "tcp", own) {
		t.Fatal("accepted missing, foreign or wrong listener")
	}
}
