package cli

import (
	"flag"
	"io"

	"warren/core/routing"
	"warren/core/vps"
	"warren/core/vps/remote"
)

func runVPS(args []string, stdout, stderr io.Writer) int {
	fail := func(err error) int { return scopedReply(stderr, "vps", "failed", nil, nil, err) }
	if len(args) == 0 {
		return fail(argumentError())
	}
	f := flag.NewFlagSet(args[0], flag.ContinueOnError)
	f.SetOutput(io.Discard)
	if args[0] != "plan" && args[0] != "simulate" {
		home := f.String("home", "", "")
		var id string
		var port int
		switch args[0] {
		case "prepare":
			f.IntVar(&port, "port", 0, "")
		case "apply", "resume", "rollback", "status":
			f.StringVar(&id, "id", "", "")
		case "inspect", "backup":
		default:
			return fail(argumentError())
		}
		if f.Parse(args[1:]) != nil || f.NArg() != 0 || *home == "" || args[0] == "prepare" && (port < 1024 || port > 65535) || (args[0] == "apply" || args[0] == "rollback" || args[0] == "resume") && id == "" {
			return fail(argumentError())
		}
		result, err := remote.Run(*home, args[0], id, port)
		if err != nil {
			return fail(err)
		}
		return scopedReply(stdout, "vps", args[0], result, nil, nil)
	}
	config := f.String("config", "", "")
	inventory := f.String("inventory", "", "")
	var fault string
	var step int
	if args[0] == "simulate" {
		f.StringVar(&fault, "fault", "", "")
		f.IntVar(&step, "step", 0, "")
	}
	if f.Parse(args[1:]) != nil || f.NArg() != 0 || *config == "" || *inventory == "" {
		return fail(argumentError())
	}
	m, err := routing.ReadModel(*config)
	if err != nil {
		return fail(err)
	}
	data, err := readBounded(*inventory, routing.MaxModelBytes)
	if err != nil {
		return fail(err)
	}
	inv, err := vps.Decode(data)
	if err != nil {
		return fail(err)
	}
	if args[0] == "plan" {
		plan, err := vps.Build(inv, m)
		if err != nil {
			return fail(err)
		}
		return scopedReply(stdout, "vps", "planned", plan, nil, nil)
	}
	sim, err := vps.Simulate(inv, m, fault, step)
	if err != nil {
		return fail(err)
	}
	return scopedReply(stdout, "vps", "simulated", sim, nil, nil)
}

func runHop(args []string, stdout, stderr io.Writer) int {
	fail := func(err error) int { return scopedReply(stderr, "hop", "failed", nil, nil, err) }
	if len(args) == 0 {
		return fail(argumentError())
	}
	f := flag.NewFlagSet(args[0], flag.ContinueOnError)
	f.SetOutput(io.Discard)
	home := f.String("home", "", "")
	var port int
	var id string
	var persistent, reverse, autoReturn bool
	var order, direct, name string
	switch args[0] {
	case "prepare":
		f.IntVar(&port, "port", 0, "")
		f.BoolVar(&persistent, "persistent", false, "")
		f.BoolVar(&reverse, "reverse", false, "")
		f.StringVar(&order, "paths", "", "")
		f.StringVar(&direct, "direct-id", "", "")
		f.BoolVar(&autoReturn, "auto-return", false, "")
	case "rotate":
		f.StringVar(&id, "id", "", "")
		f.IntVar(&port, "port", 0, "")
		f.StringVar(&name, "sni", "", "")
	case "finalize", "revoke", "publish", "check", "activate", "verify", "rollback", "remove", "status", "health", "pause", "resume", "recover":
		f.StringVar(&id, "id", "", "")
	default:
		return fail(argumentError())
	}
	if f.Parse(args[1:]) != nil || f.NArg() != 0 || *home == "" || args[0] != "prepare" && id == "" || args[0] == "prepare" && (port < 1024 || port > 65533 || reverse && port > 65531) {
		return fail(argumentError())
	}
	emptyName := false
	f.Visit(func(v *flag.Flag) {
		if v.Name == "paths" && order == "" || v.Name == "direct-id" && direct == "" {
			emptyName = true
		}
	})
	if emptyName {
		return fail(argumentError())
	}
	paths, err := remote.ParsePaths(order, direct, autoReturn)
	if err != nil || paths != nil && (reverse || port > 65531) {
		return fail(argumentError())
	}
	report, err := remote.RunMaintenance(*home, args[0], id, port, persistent, reverse, paths, name)
	if err != nil {
		return fail(err)
	}
	result := report.State
	if report.Health != nil {
		result = report.Health.Condition
	}
	return scopedReply(stdout, "hop", result, report, nil, nil)
}
