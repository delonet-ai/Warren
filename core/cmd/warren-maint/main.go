package main

import (
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"strconv"
	"time"
	"warren/core/maintenance"
)

func require(ok bool) {
	if !ok {
		fmt.Fprintln(os.Stderr, "Warren: проверьте параметры, права и комплект файлов")
		os.Exit(1)
	}
}
func put(path string, data []byte) {
	f, e := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_EXCL, 0600)
	require(e == nil)
	_, e = f.Write(data)
	require(e == nil && f.Close() == nil)
}
func main() {
	args := os.Args[1:]
	require(len(args) > 0)
	switch args[0] {
	case "keygen":
		require(len(args) == 2)
		pub, priv, e := ed25519.GenerateKey(rand.Reader)
		require(e == nil)
		put(args[1], priv.Seed())
		put(args[1]+".pub", pub)
	case "pack":
		require(len(args) == 7)
		seed, e := os.ReadFile(args[1])
		require(e == nil)
		line, e := strconv.Atoi(args[2])
		require(e == nil)
		n, e := strconv.ParseInt(args[4], 10, 64)
		require(e == nil)
		data, e := maintenance.Build(args[5], line, args[3], n, seed)
		require(e == nil)
		put(args[6], data)
	case "list":
		fmt.Println(`{"stable":{},"beta":{},"upgrade":{"hash":""},"upgrade-file":{"hash":""},"protect":{},"status":{},"inspect":{},"apply":{"hash":""},"confirm":{"hash":""},"rollback":{"hash":""}}`)
	case "call":
		require(len(args) == 2)
		switch args[1] {
		case "stable", "beta", "upgrade", "upgrade-file", "protect", "status", "inspect", "apply", "confirm", "rollback":
		default:
			os.Exit(2)
		}
		var req struct{ Hash string }
		require(json.NewDecoder(io.LimitReader(os.Stdin, 4096)).Decode(&req) == nil)
		json.NewEncoder(os.Stdout).Encode(maintenance.Live(args[1], req.Hash))
	case "watch":
		go maintenance.WatchReleases()
		for {
			if !maintenance.Live("tick", "").OK {
				time.Sleep(26 * time.Second)
			}
			time.Sleep(4 * time.Second)
		}
	case "boot", "status", "rollback":
		hash := ""
		if args[0] == "rollback" {
			hash = maintenance.Live("status", "").Hash
		}
		res := maintenance.Live(args[0], hash)
		json.NewEncoder(os.Stdout).Encode(res)
		require(res.OK)
	default:
		os.Exit(2)
	}
}
