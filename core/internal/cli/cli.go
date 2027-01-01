package cli

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"flag"
	"io"

	"warren/core/lab"
	"warren/core/routing"
	"warren/core/vps"
	"warren/core/vps/remote"
)

type response struct {
	APIVersion       int      `json:"api_version"`
	RequestID        string   `json:"request_id"`
	OperationID      *string  `json:"operation_id"`
	Scope            string   `json:"scope"`
	DesiredRevision  *uint64  `json:"desired_revision"`
	ActiveGeneration *string  `json:"active_generation"`
	Result           string   `json:"result"`
	Data             any      `json:"data,omitempty"`
	Errors           []string `json:"errors"`
	Warnings         []string `json:"warnings"`
}

func reply(w io.Writer, result string, data any, warnings []string, err error) int {
	return scopedReply(w, "routing", result, data, warnings, err)
}

func scopedReply(w io.Writer, scope, result string, data any, warnings []string, err error) int {
	id := make([]byte, 16)
	if _, e := rand.Read(id); e != nil {
		return 4
	}
	out := response{APIVersion: 1, RequestID: hex.EncodeToString(id), Scope: scope, Result: result, Data: data, Errors: []string{}, Warnings: warnings}
	if out.Warnings == nil {
		out.Warnings = []string{}
	}
	code := 0
	if err != nil {
		out.Result = "failed"
		out.Data = nil
		out.Errors = []string{err.Error()}
		code = routing.ExitCode(err)
	}
	if e := json.NewEncoder(w).Encode(out); e != nil {
		return 4
	}
	return code
}
func argumentError() error {
	return &routing.Error{Code: 2, Message: "неподдержанная команда или аргументы; используйте --help"}
}
func readBounded(path string, limit int) ([]byte, error) {
	return routing.ReadInput(path, limit)
}

// Run dispatches offline route commands, filesystem-only store commands, and
// explicit lab runtime commands. Only explicit VPS and Hop commands may invoke SSH.
func Run(args []string, stdout, stderr io.Writer) int {
	if len(args) == 4 && args[0] == "chat" {
		reply, e := lab.Chat(args[1], args[2], args[3])
		if e != nil {
			return 4
		}
		_, _ = io.WriteString(stdout, reply+"\n")
		return 0
	}
	if len(args) > 0 && args[0] == "hop" {
		return runHop(args[1:], stdout, stderr)
	}
	if len(args) > 0 && args[0] == "vps" {
		return runVPS(args[1:], stdout, stderr)
	}
	if len(args) == 2 && args[0] == "awg-service" {
		if runAWGService(args[1]) != nil {
			return 4
		}
		return 0
	}
	if len(args) == 1 && args[0] == "backup-local" {
		name, err := remote.SaveLocal()
		if err != nil {
			return 4
		}
		if _, err = io.WriteString(stdout, name+"\n"); err != nil {
			return 4
		}
		return 0
	}
	if len(args) == 1 && args[0] == "backup-watch" {
		remote.BackupWatch()
		return 0
	}
	if len(args) == 2 && args[0] == "backup-worker" {
		if remote.BackupWorker(args[1]) != nil {
			return 4
		}
		return 0
	}
	if len(args) == 2 && args[0] == "service-worker" {
		if runServiceWorker(args[1]) != nil {
			return 4
		}
		return 0
	}
	if len(args) > 0 && args[0] == "panel-worker" {
		if lab.PanelWorker(args[1:]) != nil {
			return 4
		}
		return 0
	}
	if len(args) > 0 && args[0] == "panel" {
		return runPanel(args[1:], stdout)
	}
	if len(args) > 0 && args[0] == "split" {
		return runSplit(args[1:], stdout, stderr)
	}
	if len(args) > 0 && args[0] == "runtime" {
		return runRuntime(args[1:], stdout, stderr)
	}
	if len(args) > 0 && args[0] == "store" {
		return runStore(args[1:], stdout, stderr)
	}
	if len(args) > 0 && args[0] == "lab" {
		return runLab(args[1:], stdout, stderr)
	}
	fail := func(e error) int { return reply(stderr, "failed", nil, nil, e) }
	if len(args) == 1 && (args[0] == "--help" || args[0] == "-h") {
		_, e := io.WriteString(stdout, "Warren core: offline-команды и явный W2 lab runtime\n  capabilities\n  hop prepare --home DIR --port N [--persistent] [--reverse | --paths direct,reverse --direct-id ID [--auto-return]]\n  hop rotate --home DIR --id ID --port N [--sni NAME]\n  hop publish|check|activate|verify|health|pause|resume|recover|rollback|remove|revoke|finalize|forget|status --home DIR --id ID\n  panel services|service_plan|service_run\n  vps inspect|backup --home DIR\n  vps prepare --home DIR --port N\n  vps apply|resume|rollback|status --home DIR --id ID\n  vps plan --config FILE --inventory FILE\n  vps simulate --config FILE --inventory FILE [--fault before-write|after-write|foreign-owner --step N]\n  split plan --input-dir DIR\n  split groups --input-dir DIR [--changes FILE]\n  split check --input-dir DIR --cases FILE\n  split edit --input-dir DIR --changes FILE --output-dir NEW_DIR\n  split install --input-dir DIR --engine /path/to/mihomo (только чистый R5S)\n  split stage --input-dir DIR --expected-revision N\n  route validate --config FILE --lists-dir DIR [--credentials-dir DIR] [--profile FILE]\n  route plan --config FILE --lists-dir DIR --credentials-dir DIR [--output-dir NEW_DIR] [--previous-plan FILE] [--profile FILE]\n  route explain --config FILE --lists-dir DIR --source IPv4 [--interface NAME] [--domain NAME] [--destination IPv4] [--profile FILE]\nПлан не применяет сеть. Production route apply/status/rollback ещё не реализованы. W2: lab prepare/serve/apply/status/recover/fault-on/fault-off --home DIR.\nХранилище: store init/stage/stage-previous/status/verify/prune --root DIR. Оно не применяет маршруты.\nW3: runtime bind/apply/reconcile/recover/status/check-exit/boot-enable/boot-hold/supervise --root /etc/warren/routing-generations; только тестовый OpenWrt, без cold-boot гарантии.\n")
		if e != nil {
			return 4
		}
		return 0
	}
	if len(args) == 1 && args[0] == "capabilities" {
		return reply(stdout, "capabilities", map[string]any{
			"core_version": routing.CompilerVersion, "api_version": 1, "schema_version": 1, "supported_routing_schemas": []int{routing.SchemaVersion, routing.SelectionSchema}, "manifest_version": 1,
			"backend": "mihomo", "engine_version": routing.EngineVersion, "mode": "offline", "apply": false,
			"lab_runtime": true, "generation_store": true, "persistent_lab_runtime": true,
			"persistent_lab_engine": map[string]string{"version": lab.PatchedEngineVersion, "sha256": lab.PatchedEngineSHA256},
			"boot_protection":       true, "automatic_reconcile": true, "store_runtime_apply": false,
			"commands": []string{"route validate", "route plan", "route explain", "split plan", "split edit", "split check", "split groups", "vps plan", "vps simulate", "vps inspect", "vps backup", "vps prepare", "vps apply", "vps status", "vps resume", "vps rollback", "hop prepare", "hop publish", "hop check", "hop activate", "hop verify", "hop rollback", "hop remove", "hop status", "hop health", "hop pause", "hop resume", "hop recover", "hop rotate", "hop finalize", "hop revoke", "hop forget", "panel services", "panel service_plan", "panel service_run"},
			"vps":      map[string]any{"schema_version": vps.SchemaVersion, "offline": true, "apply": false, "ssh_staging": true, "ssh_apply": "loopback", "ssh_backup": true, "ssh_rollback": true, "hop_general": true, "hop_reverse": true, "hop_lifecycle": true, "exit_paths": true, "hop_rotation": true, "hop_revocation": true},
			"limits":   map[string]int{"model_bytes": routing.MaxModelBytes, "snapshot_bytes": routing.MaxListBytes, "total_snapshot_bytes": routing.MaxTotalListBytes},
		}, nil, nil)
	}
	if len(args) < 2 || args[0] != "route" || (args[1] != "validate" && args[1] != "plan" && args[1] != "explain") {
		return fail(argumentError())
	}
	op := args[1]
	f := flag.NewFlagSet(op, flag.ContinueOnError)
	f.SetOutput(io.Discard)
	config := f.String("config", "", "")
	lists := f.String("lists-dir", "", "")
	profile := f.String("profile", "", "")
	var credentials, output, previous *string
	var source, incoming, domain, destination *string
	if op == "validate" || op == "plan" {
		credentials = f.String("credentials-dir", "", "")
	}
	if op == "plan" {
		output = f.String("output-dir", "", "")
		previous = f.String("previous-plan", "", "")
	}
	if op == "explain" {
		source = f.String("source", "", "")
		incoming = f.String("interface", "", "")
		domain = f.String("domain", "", "")
		destination = f.String("destination", "", "")
	}
	if e := f.Parse(args[2:]); e != nil || len(f.Args()) != 0 || *config == "" {
		return fail(argumentError())
	}
	m, e := routing.ReadModel(*config)
	if e != nil {
		return fail(e)
	}
	if *profile != "" {
		b, e := readBounded(*profile, routing.MaxModelBytes)
		if e != nil {
			return fail(e)
		}
		p, e := routing.DecodeProfile(b)
		if e != nil {
			return fail(e)
		}
		m, e = routing.MergeProfile(m, p)
		if e != nil {
			return fail(e)
		}
	}
	if len(m.Lists) > 0 && *lists == "" {
		return fail(&routing.Error{Code: 2, Message: "нужен --lists-dir"})
	}
	p, e := routing.Load(m, *lists)
	if e != nil {
		return fail(e)
	}
	switch op {
	case "validate":
		checked := false
		warnings := []string{}
		if *credentials != "" {
			if _, e = routing.ReadCredentials(m, *credentials); e != nil {
				return fail(e)
			}
			checked = true
		} else {
			warnings = append(warnings, "Проверена модель и списки; credentials не проверялись.")
		}
		return reply(stdout, "valid", map[string]any{"model_hash": routing.ModelHash(m), "credentials_checked": checked, "ready_to_apply": false}, warnings, nil)
	case "explain":
		if *source == "" {
			return fail(argumentError())
		}
		d, e := p.Explain(routing.Query{Source: *source, Interface: *incoming, Domain: *domain, Destination: *destination})
		if e != nil {
			return fail(e)
		}
		return reply(stdout, "explained", d, []string{"Статическое решение модели; фактический путь, DNS-кэш и доступность выхода не измерялись."}, nil)
	case "plan":
		if *credentials == "" && len(m.Endpoints) > 0 {
			return fail(&routing.Error{Code: 2, Message: "для генерации нужен --credentials-dir"})
		}
		creds, e := routing.ReadCredentials(m, *credentials)
		if e != nil {
			return fail(e)
		}
		var old *routing.Plan
		if *previous != "" {
			b, e := readBounded(*previous, 4*routing.MaxModelBytes)
			if e != nil {
				return fail(e)
			}
			v, e := routing.ReadPreviousPlan(b)
			if e != nil {
				return fail(e)
			}
			old = &v
		}
		plan, files, e := routing.Compile(p, creds, old)
		if e != nil {
			return fail(e)
		}
		if *output != "" {
			if e = routing.WriteBundle(*output, files); e != nil {
				return fail(e)
			}
		}
		return reply(stdout, "planned", plan, []string{"Offline-план нельзя применить; inventory, revision credentials и проверки платформы будут получены на W2/W3."}, nil)
	}
	return fail(argumentError())
}
