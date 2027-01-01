package routing

import (
	"bytes"
	"regexp"
	"strings"
)

// Restore the compiled providers without relying on the original upload directory.
// Verify canonical encoding and digest before consulting the model.
func FromProviders(plan Plan, read func(string) ([]byte, error)) (Prepared, error) {
	p := Prepared{nil, plan.Model, map[string]Snapshot{}}
	total, patterns := 0, 0
	for _, s := range plan.Snapshots {
		data, e := read("lists/" + listName(s.ID) + ".txt")
		total += len(data)
		if e != nil || len(data) > MaxListBytes || total > MaxTotalListBytes {
			return Prepared{}, invalid("provider", "не удалось прочитать список")
		}
		s.Entries = []string{}
		for line := range strings.Lines(string(data)) {
			v := strings.TrimSuffix(line, "\n")
			if s.Kind == "domain-suffix" {
				v = strings.TrimPrefix(v, "+.")
			}
			if s.Kind == "domain-regex" {
				v = strings.TrimPrefix(v, "DOMAIN-REGEX,")
				patterns++
				if patterns > 64 {
					return Prepared{}, invalid("provider", "слишком много шаблонов")
				}
				re, err := regexp.Compile(v)
				if err != nil {
					return Prepared{}, invalid("provider", "ошибка шаблона")
				}
				s.patterns = append(s.patterns, re)
			}
			s.Entries = append(s.Entries, v)
		}
		if len(s.Entries) != s.Count || validateSnapshot(s) != nil || !bytes.Equal(snapshotData(s), data) {
			return Prepared{}, invalid("provider", "список не соответствует плану")
		}
		p.snapshots[s.ID] = s
	}
	return p, nil
}
