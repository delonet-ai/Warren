package cli

import (
	"context"
	"flag"
	"io"
	"os"
	"os/signal"
	"strconv"
	"syscall"

	"warren/core/lab"
	"warren/core/state"
	"warren/core/vps/remote"
)

func runRuntime(args []string, stdout, stderr io.Writer) int {
	fail := func(e error) int { return reply(stderr, "failed", nil, nil, e) }
	if len(args) == 0 {
		return fail(argumentError())
	}
	action := args[0]
	switch action {
	case "bind", "pin-device", "apply", "reconcile", "recover", "status", "check-exit", "boot-enable", "boot-hold", "supervise", "geo-guard":
	default:
		return fail(argumentError())
	}
	f := flag.NewFlagSet("runtime "+action, flag.ContinueOnError)
	f.SetOutput(io.Discard)
	root := f.String("root", "", "")
	var config, revision, group string
	if action == "check-exit" {
		f.StringVar(&group, "group", "", "")
	}
	if action == "bind" {
		f.StringVar(&config, "config", "", "")
	}
	if action == "apply" || action == "recover" || action == "boot-enable" || action == "pin-device" {
		f.StringVar(&revision, "expected-revision", "", "")
	}
	if e := f.Parse(args[1:]); e != nil || len(f.Args()) != 0 || *root == "" {
		return fail(argumentError())
	}
	var expected uint64
	if action == "apply" || action == "recover" || action == "boot-enable" || action == "pin-device" {
		v, e := strconv.ParseUint(revision, 10, 64)
		if e != nil || revision != strconv.FormatUint(v, 10) {
			return fail(argumentError())
		}
		expected = v
	}
	if action == "bind" {
		if config == "" {
			return fail(argumentError())
		}
		if e := lab.BindPersistent(*root, config); e != nil {
			return fail(e)
		}
		return reply(stdout, "runtime-bound", map[string]any{"cold_boot_guarantee": false, "production_apply": false}, nil, nil)
	}
	s, b, e := lab.OpenPersistent(*root)
	if e != nil {
		return fail(e)
	}
	c := state.NewCoordinator(s, b)
	switch action {
	case "pin-device":
		e = b.PinDevice(s, expected)
	case "geo-guard":
		if e = b.GeoGuard(os.Stdin, stdout); e != nil {
			return fail(e)
		}
		return 0
	case "supervise":
		ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
		defer cancel()
		e = b.Supervise(ctx, s, remote.AWGRepairer())
		if ctx.Err() != nil {
			remote.ReleaseAWGQueues()
		}
		if e != nil {
			return fail(e)
		}
		return 0
	case "boot-enable":
		e = b.EnableBoot(s, expected)
		if e == nil {
			e = c.Reconcile()
		}
		if e == nil {
			e = lab.StartPersistentSupervisor()
		}
	case "boot-hold":
		e = b.BootHold(s)
	case "check-exit":
		e = b.CheckGroup(group)
	case "apply":
		e = c.Apply(expected)
	case "reconcile":
		e = c.Reconcile()
	case "recover":
		e = c.Recover(expected)
	}
	if e != nil {
		return fail(e)
	}
	data, e := b.RuntimeStatus(s)
	if e != nil {
		return fail(e)
	}
	return reply(stdout, "runtime-"+action, data, []string{"Изолированный W3 runtime: boot-защита требует boot-enable; production-приёмка не завершена."}, nil)
}
