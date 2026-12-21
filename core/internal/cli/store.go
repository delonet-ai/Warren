package cli

import (
	"flag"
	"io"
	"strconv"
	"warren/core/routing"
	"warren/core/state"
)

func runStore(args []string, stdout, stderr io.Writer) int {
	fail := func(e error) int { return reply(stderr, "failed", nil, nil, e) }
	if len(args) == 0 {
		return fail(argumentError())
	}
	action := args[0]
	switch action {
	case "init", "stage", "stage-previous", "status", "verify", "prune":
	default:
		return fail(argumentError())
	}
	f := flag.NewFlagSet("store "+action, flag.ContinueOnError)
	f.SetOutput(io.Discard)
	root := f.String("root", "", "")
	var in state.Input
	var revision, generation string
	if action == "stage" {
		f.StringVar(&in.Bundle, "bundle", "", "")
		f.StringVar(&in.Engine, "engine", "", "")
		f.StringVar(&in.EngineSHA256, "engine-sha256", "", "")
		f.StringVar(&in.EngineBuild, "engine-build", "", "")
	}
	if action == "stage" || action == "stage-previous" {
		f.StringVar(&revision, "expected-revision", "", "")
	}
	if action == "verify" || action == "stage-previous" {
		f.StringVar(&generation, "generation", "", "")
	}
	if e := f.Parse(args[1:]); e != nil || len(f.Args()) != 0 || *root == "" {
		return fail(argumentError())
	}
	if action == "init" {
		_, e := state.Init(*root)
		if e != nil {
			return fail(e)
		}
		return reply(stdout, "store-initialized", map[string]any{"ready_to_apply": false, "runtime_verified": false}, nil, nil)
	}
	s, e := state.Open(*root)
	if e != nil {
		return fail(e)
	}
	switch action {
	case "status":
		value, e := s.Status()
		if e != nil {
			return fail(e)
		}
		return reply(stdout, "store-status", value, nil, nil)
	case "stage", "stage-previous":
		parsed, e := strconv.ParseUint(revision, 10, 64)
		if e != nil || revision != strconv.FormatUint(parsed, 10) {
			return fail(argumentError())
		}
		in.ExpectedRevision = parsed
		var value state.Generation
		if action == "stage-previous" {
			value, e = s.StagePrevious(generation, parsed)
		} else {
			value, e = s.Stage(in)
		}
		if e != nil {
			return fail(e)
		}
		return reply(stdout, "store-staged", map[string]any{"generation": value, "ready_to_apply": false, "runtime_verified": false}, []string{"Поколение сохранено; сеть и процессы не изменялись."}, nil)
	case "verify":
		if e := s.Verify(generation); e != nil {
			return fail(e)
		}
		return reply(stdout, "store-verified", map[string]any{"generation": generation, "runtime_verified": false}, nil, nil)
	case "prune":
		removed, e := s.Prune()
		if e != nil {
			return fail(e)
		}
		return reply(stdout, "store-pruned", map[string]any{"removed": removed}, nil, nil)
	default:
		return fail(&routing.Error{Code: 2, Message: "неподдержанная операция хранилища"})
	}
}
