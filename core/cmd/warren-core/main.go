package main

import (
	"os"
	"path/filepath"
	"warren/core/internal/cli"
	"warren/core/lab"
	"warren/core/vivpn"
)

func main() {
	if filepath.Base(os.Args[0]) == "vivpn" {
		if len(os.Args) == 2 && os.Args[1] == "boot" {
			if vivpn.Boot(lab.ViVPNBootReady) != nil {
				os.Exit(4)
			}
			return
		}
		if len(os.Args) == 2 && os.Args[1] == "clients" && vivpn.Owned() {
			if lab.ViVPNClients(os.Stdout) != nil {
				os.Exit(4)
			}
			return
		}
		os.Exit(vivpn.Run(os.Args[1:], os.Stdin, os.Stdout))
	}
	os.Exit(cli.Run(os.Args[1:], os.Stdout, os.Stderr))
}
