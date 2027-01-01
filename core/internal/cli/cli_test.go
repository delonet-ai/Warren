package cli

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"warren/core/lab"
)

func paths(t *testing.T) (string, string, string) {
	t.Helper()
	base := "../../../docs/warren-next/examples"
	dir := t.TempDir()
	credentials := filepath.Join(dir, "credentials")
	if e := os.Mkdir(credentials, 0700); e != nil {
		t.Fatal(e)
	}
	for _, id := range []string{"lab-main", "lab-ai"} {
		cred := map[string]any{"schema_version": 1, "uuid": "deadc0de-1234-4234-8234-123456789abc", "server_name": "origin.example.test", "public_key": strings.Repeat("A", 43), "short_id": "0123456789abcdef", "client_fingerprint": "chrome", "flow": "xtls-rprx-vision", "packet_encoding": "xudp"}
		b, _ := json.Marshal(cred)
		if e := os.WriteFile(filepath.Join(credentials, id+".json"), b, 0600); e != nil {
			t.Fatal(e)
		}
	}
	return base + "/routing-policy.json", base + "/lists", credentials
}
func invoke(t *testing.T, args ...string) (int, map[string]any, string) {
	t.Helper()
	var out, err bytes.Buffer
	code := Run(args, &out, &err)
	text := out.String()
	if code != 0 {
		text = err.String()
		if out.Len() != 0 {
			t.Fatal("error wrote success output")
		}
	}
	var result map[string]any
	if e := json.Unmarshal([]byte(text), &result); e != nil {
		t.Fatalf("invalid response: %q %v", text, e)
	}
	return code, result, text
}
func TestCLIValidateExplainPlanAndDiff(t *testing.T) {
	config, lists, creds := paths(t)
	code, r, _ := invoke(t, "capabilities")
	if code != 0 || r["data"].(map[string]any)["apply"] != false {
		t.Fatal("capabilities false readiness")
	}
	pin := r["data"].(map[string]any)["persistent_lab_engine"].(map[string]any)
	if pin["version"] != lab.PatchedEngineVersion || pin["sha256"] != lab.PatchedEngineSHA256 {
		t.Fatal("bundle engine pin differs from runtime")
	}
	code, r, _ = invoke(t, "route", "validate", "--config", config, "--lists-dir", lists)
	if code != 0 || r["data"].(map[string]any)["credentials_checked"] != false || len(r["warnings"].([]any)) == 0 {
		t.Fatal("model-only validation falsely checked credentials")
	}
	code, r, _ = invoke(t, "route", "validate", "--config", config, "--lists-dir", lists, "--credentials-dir", creds)
	if code != 0 || r["data"].(map[string]any)["credentials_checked"] != true {
		t.Fatal("credential validation failed")
	}
	code, r, _ = invoke(t, "route", "explain", "--config", config, "--lists-dir", lists, "--source", "192.0.2.42", "--domain", "llm.example.test")
	if code != 0 || r["data"].(map[string]any)["group_ref"] != "priority-exit" {
		t.Fatal("priority CLI decision")
	}
	code, r, _ = invoke(t, "route", "explain", "--config", config, "--lists-dir", lists, "--source", "192.0.2.42", "--destination", "203.0.113.1")
	if code != 0 || r["data"].(map[string]any)["state"] != "unknown" {
		t.Fatal("CLI guessed domain")
	}
	out := filepath.Join(t.TempDir(), "candidate")
	code, r, text := invoke(t, "route", "plan", "--config", config, "--lists-dir", lists, "--credentials-dir", creds, "--output-dir", out)
	if code != 0 {
		t.Fatal(text)
	}
	if strings.Contains(text, "deadc0de-1234-4234-8234-123456789abc") || strings.Contains(text, strings.Repeat("A", 43)) {
		t.Fatal("credential in CLI output")
	}
	data := r["data"].(map[string]any)
	if data["expected_revision"] != nil || data["ready_to_apply"] != false {
		t.Fatal("offline plan could be applied")
	}
	code, r, text = invoke(t, "route", "plan", "--config", config, "--lists-dir", lists, "--credentials-dir", creds, "--previous-plan", filepath.Join(out, "plan.json"))
	if code != 0 {
		t.Fatal(text)
	}
	if len(r["data"].(map[string]any)["changes"].([]any)) != 0 {
		t.Fatal("same bundle differs")
	}
	code, _, _ = invoke(t, "route", "plan", "--config", config, "--lists-dir", lists, "--credentials-dir", creds, "--output-dir", out)
	if code != 3 {
		t.Fatalf("output conflict exit code %d", code)
	}
}
func TestCLIRejectsBeforeSideEffects(t *testing.T) {
	config, lists, creds := paths(t)
	out := filepath.Join(t.TempDir(), "must-not-exist")
	code, _, _ := invoke(t, "route", "apply", "--config", config)
	if code != 2 {
		t.Fatal("apply unexpectedly accepted")
	}
	code, _, _ = invoke(t, "route", "plan", "--config", config, "--lists-dir", lists)
	if code != 2 {
		t.Fatal("missing credentials allowed")
	}
	code, _, _ = invoke(t, "route", "explain", "--config", config, "--lists-dir", lists)
	if code != 2 {
		t.Fatal("missing source allowed")
	}
	canary := "SECRET_CANARY_IN_ARGUMENT"
	code, _, text := invoke(t, "route", "plan", "--"+canary)
	if code != 2 || strings.Contains(text, canary) {
		t.Fatal("argument error leaks input")
	}
	_ = os.WriteFile(filepath.Join(creds, "lab-ai.json"), []byte(`{"uuid":"`+canary+`"}`), 0600)
	code, _, text = invoke(t, "route", "plan", "--config", config, "--lists-dir", lists, "--credentials-dir", creds, "--output-dir", out)
	if code != 2 || strings.Contains(text, canary) {
		t.Fatalf("invalid secret leaked: %s", text)
	}
	if _, e := os.Stat(out); !os.IsNotExist(e) {
		t.Fatal("invalid plan created output")
	}
	code, _, _ = invoke(t, "route", "validate", "--config", filepath.Join(t.TempDir(), "absent"))
	if code != 4 {
		t.Fatal("input I/O error code")
	}
	var b bytes.Buffer
	if Run([]string{"--help"}, &b, &b) != 0 || !strings.Contains(b.String(), "offline") {
		t.Fatal("help")
	}
}

func TestStoreCLIReportsMetadataOnlyAndRejectsApply(t *testing.T) {
	root := filepath.Join(t.TempDir(), "store")
	code, _, text := invoke(t, "store", "apply", "--root", root)
	if code != 2 {
		t.Fatal(text)
	}
	if _, e := os.Stat(root); !os.IsNotExist(e) {
		t.Fatal("unsupported apply created state")
	}
	code, r, text := invoke(t, "store", "init", "--root", root)
	if code != 0 || r["data"].(map[string]any)["ready_to_apply"] != false {
		t.Fatal(text)
	}
	code, r, text = invoke(t, "store", "status", "--root", root)
	if code != 0 {
		t.Fatal(text)
	}
	data := r["data"].(map[string]any)
	if data["ready_to_apply"] != false || data["runtime_verified"] != false || data["mode"] != "persistent-metadata-only" || data["state"].(map[string]any)["enabled"] != false {
		t.Fatal("filesystem status claims runtime readiness")
	}
	code, _, _ = invoke(t, "store", "init", "--root", root)
	if code != 3 {
		t.Fatal("existing state overwritten")
	}
}

func TestRuntimeCLIRejectsHostRootAndMissingRevision(t *testing.T) {
	root := filepath.Join(t.TempDir(), "must-not-exist")
	for _, args := range [][]string{
		{"runtime", "apply", "--root", root},
		{"runtime", "apply", "--root", root, "--expected-revision", "0"},
		{"runtime", "enable", "--root", root},
	} {
		code, _, text := invoke(t, args...)
		if code != 2 {
			t.Fatal("runtime host/argument admission failed", text)
		}
	}
	if _, e := os.Stat(root); !os.IsNotExist(e) {
		t.Fatal("runtime command created host state")
	}
}

func TestSplitGroupPreview(t *testing.T) {
	_, _, credentials := paths(t)
	dir := filepath.Dir(credentials)
	if e := os.Chmod(dir, 0700); e != nil {
		t.Fatal(e)
	}
	if e := os.Mkdir(filepath.Join(dir, "lists"), 0700); e != nil {
		t.Fatal(e)
	}
	for _, file := range []string{"routing.json", "binding.json", "lists/blocked.txt", "lists/direct.txt", "lists/proxy.txt", "lists/proxy-ip.txt", "lists/aitools.txt", "lists/personal-ai.txt"} {
		data, e := os.ReadFile(filepath.Join("../../../docs/warren-next/examples/home", file))
		if e != nil {
			t.Fatal(e)
		}
		if e = os.WriteFile(filepath.Join(dir, file), data, 0600); e != nil {
			t.Fatal(e)
		}
	}
	args := []string{"split", "groups", "--input-dir", dir}
	code, r, _ := invoke(t, args...)
	if code != 0 {
		t.Fatal(r["errors"])
	}
	hash := r["data"].(map[string]any)["candidate_hash"].(string)
	change := filepath.Join(dir, "draft.json")
	raw := `{"version":2,"expected_candidate_hash":"` + hash + `","changes":{"groups":[{"op":"update","id":"aitools","name":"ИИ"}],"assignments":[{"list_ref":"proxy","group_ref":"aitools"}]},"queries":[{"source":"192.0.2.42","domain":"youtube.com"}]}`
	if e := os.WriteFile(change, []byte(raw), 0600); e != nil {
		t.Fatal(e)
	}
	args = append(args, "--changes", change)
	code, r, text := invoke(t, args...)
	if code != 0 || !strings.Contains(text, "ИИ") || strings.Contains(text, "youtube.com") || strings.Contains(text, "203.0.113.") {
		t.Fatal("unsafe or missing preview", code)
	}
	data := r["data"].(map[string]any)
	diff := data["decisions"].([]any)[0].(map[string]any)
	if data["ready_to_apply"] != false || diff["before"].(map[string]any)["group_ref"] != "general" || diff["after"].(map[string]any)["group_ref"] != "aitools" {
		t.Fatal("bad comparison")
	}
	if e := os.Chmod(change, 0644); e != nil {
		t.Fatal(e)
	}
	if code, _, _ := invoke(t, args...); code != 2 {
		t.Fatal("accepted public draft")
	}
	if code, _, _ := invoke(t, append(args, "--output-dir", dir)...); code != 2 {
		t.Fatal("accepted output flag")
	}
}
