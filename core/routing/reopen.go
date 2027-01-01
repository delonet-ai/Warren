package routing

import (
	"bytes"
	"strconv"
	"strings"
)

// ReopenSplit recovers credentials only from this compiler's private, immutable
// output. Require a byte-identical recompile, never accept user-supplied YAML.
func ReopenSplit(p Prepared, cfg []byte, lan, priority string, extra ...string) (map[string]Credential, error) {
	bad := invalid("generation", "не удалось сверить параметры выходов")
	_, tail, ok := strings.Cut(string(cfg), "\n\"proxies\":\n")
	if !ok {
		return nil, bad
	}
	byName := map[string]string{}
	for _, ep := range p.model.Endpoints {
		byName[endpointName(ep.ID)] = ep.CredentialRef
	}
	creds := map[string]Credential{}
	var fields map[string]string
	finish := func() bool {
		if fields == nil {
			return true
		}
		if fields["name"] == vpnProxy && fields["type"] == "direct" {
			return true
		} // exact recompile still required
		ref := byName[fields["name"]]
		if ref == "" {
			return false
		}
		delete(byName, fields["name"])
		sid := fields["short-id"]
		flow := fields["flow"]
		if flow == "" {
			flow = "none"
		}
		c := Credential{1, fields["uuid"], fields["servername"], fields["public-key"], &sid, fields["client-fingerprint"], flow, fields["packet-encoding"]}
		if validateCredential(c) != nil {
			return false
		}
		creds[ref] = c
		return true
	}
	for line := range strings.SplitSeq(tail, "\n") {
		if !strings.HasPrefix(line, " ") {
			break
		}
		if line == "  -" {
			if !finish() {
				return nil, bad
			}
			fields = map[string]string{}
			continue
		}
		key, val, yes := strings.Cut(strings.TrimSpace(line), ": ")
		if !yes || !strings.HasPrefix(val, "\"") {
			continue
		}
		k, e := strconv.Unquote(key)
		v, f := strconv.Unquote(val)
		if e != nil || f != nil || fields == nil {
			return nil, bad
		}
		fields[k] = v
	}
	if !finish() || len(byName) > 0 {
		return nil, bad
	}
	_, files, err := CompileSplit(p, creds, lan, priority, extra...)
	// Pre-H13 generations have the same model but no cached-name matching.
	// Accept only the complete old compiler output, never an edited fragment.
	if err == nil && !bytes.Equal(cfg, files["mihomo.yaml"]) {
		_, files, err = renderEngine(p, creds, nil, lan, true, "", priority, false, extra...)
	}
	if err != nil || !bytes.Equal(cfg, files["mihomo.yaml"]) {
		return nil, bad
	}
	return creds, nil
}
