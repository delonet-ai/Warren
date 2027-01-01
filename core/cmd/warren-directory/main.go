// Restricted VPS-side service. Owner operations use stdin locally, never HTTP.
package main

import (
	"encoding/json"
	"io"
	"os"
	"time"
	"warren/core/directory"
)

func main() {
	if os.Geteuid() == 0 {
		os.Exit(1)
	}
	store := directory.Store{Root: directory.Home}
	if len(os.Args) == 3 && os.Args[1] == "serve" {
		srv, e := store.Server(os.Args[2])
		if e != nil || srv.ListenAndServeTLS("", "") != nil {
			os.Exit(1)
		}
		return
	}
	if len(os.Args) == 2 && os.Args[1] == "manage" {
		var a directory.Admin
		raw, e := io.ReadAll(io.LimitReader(os.Stdin, 65537))
		if e != nil || len(raw) > 65536 || json.Unmarshal(raw, &a) != nil {
			os.Exit(1)
		}
		code, e := store.Manage(a, time.Now())
		if e != nil {
			os.Exit(1)
		}
		if json.NewEncoder(os.Stdout).Encode(map[string]any{"ok": true, "invitation": code}) == nil {
			return
		}
	}
	os.Exit(1)
}
