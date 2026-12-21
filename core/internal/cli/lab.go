package cli

import (
	"context"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"warren/core/lab"
)

func runLab(args []string, stdout, stderr io.Writer) int {
	fail := func(e error) int { return reply(stderr, "failed", nil, nil, e) }
	if len(args) == 0 {
		return fail(argumentError())
	}
	action := args[0]
	f := flag.NewFlagSet("lab "+action, flag.ContinueOnError)
	f.SetOutput(io.Discard)
	home := f.String("home", "", "")
	var o lab.PrepareOptions
	if action == "prepare" {
		o.EndpointAddresses = map[string]string{}
		f.Func("endpoint-address", "", func(v string) error {
			id, address, ok := strings.Cut(v, "=")
			if !ok || id == "" || address == "" {
				return fmt.Errorf("expected ID=IPv4")
			}
			if _, exists := o.EndpointAddresses[id]; exists {
				return fmt.Errorf("duplicate endpoint address")
			}
			o.EndpointAddresses[id] = address
			return nil
		})
		f.StringVar(&o.Model, "config", "", "")
		f.StringVar(&o.Lists, "lists-dir", "", "")
		f.StringVar(&o.Credentials, "credentials-dir", "", "")
		f.StringVar(&o.Engine, "engine", "", "")
		f.StringVar(&o.EngineSHA256, "engine-sha256", "", "")
		f.StringVar(&o.EngineVersion, "engine-version", "", "")
		f.StringVar(&o.WANInterface, "wan-interface", "", "")
		f.StringVar(&o.WANMAC, "expected-wan-mac", "", "")
		f.StringVar(&o.BootstrapGroup, "bootstrap-group", "", "")
		f.StringVar(&o.LANIP, "lan-ip", "", "")
		f.StringVar(&o.LANPrefix, "lan-prefix", "", "")
	}
	if e := f.Parse(args[1:]); e != nil || len(f.Args()) != 0 || *home == "" {
		return fail(argumentError())
	}
	switch action {
	case "prepare":
		o.Output = *home
		s, e := lab.Prepare(o)
		if e != nil {
			return fail(e)
		}
		return reply(stdout, "lab-prepared", map[string]any{"mode": s.Mode, "interfaces": s.Interfaces, "sources": s.Sources, "production_apply": false}, nil, nil)
	case "serve":
		ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
		defer cancel()
		if e := lab.Serve(ctx, *home); e != nil {
			return fail(e)
		}
		return 0
	case "status", "apply", "recover", "fault-on", "fault-off":
		path := action
		if action == "fault-on" {
			path = "fault/on"
		}
		if action == "fault-off" {
			path = "fault/off"
		}
		data, e := lab.Request(*home, path)
		if e != nil {
			return fail(e)
		}
		warnings := []string{"W2 lab: cold-boot/upgrade гарантии ещё не реализованы."}
		if action == "recover" {
			warnings = append(warnings, "Сняты перехват и guard только этого стенда; возвращён прямой путь.")
		}
		return reply(stdout, "lab-"+action, data, warnings, nil)
	default:
		return fail(argumentError())
	}
}
