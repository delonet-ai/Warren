package cli

import (
	"flag"
	"io"
	"path/filepath"
	"strconv"

	"warren/core/lab"
	"warren/core/state"
)

func runSplit(args []string, stdout, stderr io.Writer) int {
	fail := func(e error) int { return reply(stderr, "failed", nil, nil, e) }
	if len(args) == 0 {
		return fail(argumentError())
	}
	action := args[0]
	f := flag.NewFlagSet("split "+action, flag.ContinueOnError)
	f.SetOutput(io.Discard)
	input := f.String("input-dir", "", "")
	var engine, revision, changes, output, cases string
	switch action {
	case "plan":
	case "groups":
		f.StringVar(&changes, "changes", "", "")
	case "check":
		f.StringVar(&cases, "cases", "", "")
	case "edit":
		f.StringVar(&changes, "changes", "", "")
		f.StringVar(&output, "output-dir", "", "")
	case "install":
		f.StringVar(&engine, "engine", "", "")
	case "stage":
		f.StringVar(&revision, "expected-revision", "", "")
	default:
		return fail(argumentError())
	}
	if f.Parse(args[1:]) != nil || f.NArg() != 0 || *input == "" || action == "install" && !filepath.IsAbs(engine) {
		return fail(argumentError())
	}
	var expected uint64
	if action == "stage" {
		n, err := strconv.ParseUint(revision, 10, 64)
		if err != nil || strconv.FormatUint(n, 10) != revision {
			return fail(argumentError())
		}
		expected = n
	}
	s, err := lab.LoadSplit(*input)
	if err != nil {
		return fail(err)
	}
	if action == "groups" {
		result, err := s.PreviewGroups(changes)
		if err != nil {
			return fail(err)
		}
		return reply(stdout, "split-groups", result, []string{"Офлайн-проект. Доступность выходов и конечные IP не проверялись. Профиль не изменён."}, nil)
	}
	if action == "check" {
		if cases == "" {
			return fail(argumentError())
		}
		result, err := s.CheckMatrix(cases)
		if err != nil {
			return fail(err)
		}
		return reply(stdout, "split-check", result, []string{"Проверены решения модели. Доступность сети и выходные IP не проверялись."}, nil)
	}
	if action == "edit" {
		if changes == "" || output == "" {
			return fail(argumentError())
		}
		s, err = s.Edit(*input, changes, output)
		if err != nil {
			return fail(err)
		}
	}
	d := s.Summary()
	var g state.Generation
	switch action {
	case "install":
		g, err = s.Install(engine)
	case "stage":
		g, err = s.Stage(expected)
	}
	if err != nil {
		return fail(err)
	}
	if action == "stage" || action == "install" {
		d["generation"] = g
	}
	return reply(stdout, "split-"+action, d, []string{"Маршруты не применены. При включении IPv6 блокируется на всём входном интерфейсе."}, nil)
}
