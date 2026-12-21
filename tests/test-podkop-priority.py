#!/usr/bin/env python3
"""Check the exact jq program archived from the installed Podkop patch."""

import json
import pathlib
import subprocess

patch = (pathlib.Path(__file__).resolve().parents[1] / "docs/patches/podkop-0.7.24-llm-priority.patch").read_text()
added = [line[1:] for line in patch.splitlines() if line.startswith("+") and not line.startswith("+++")]
start = next(i for i, line in enumerate(added) if ".route.rules as $all |" in line)
end = next(i for i in range(start, len(added)) if added[i].strip() == "end')")
program = "\n".join(added[start:end] + ["end"])


def apply(rules):
    result = subprocess.run(["jq", "-c", program], input=json.dumps({"route": {"rules": rules}}),
                            text=True, capture_output=True, check=True)
    return json.loads(result.stdout)["route"]["rules"]


service = {"action": "sniff"}
block = {"action": "reject", "rule_set": ["blocked"]}
exclusion = {"action": "route", "outbound": "direct-out", "rule_set": ["excluded"]}
device = {"action": "route", "outbound": "main-out", "source_ip_cidr": ["192.0.2.1/32"]}
general = {"action": "route", "outbound": "main-out", "rule_set": ["general"]}
llm = {"action": "route", "outbound": "Anthropic-out", "rule_set": ["llm"]}
llm2 = {"action": "route", "outbound": "Anthropic-out", "rule_set": ["llm-extra"]}
assert apply([service, block, exclusion, device, general, llm]) == [service, block, exclusion, llm, device, general]
assert apply([service, block, exclusion, general, llm, llm2]) == [service, block, exclusion, llm, llm2, general]
assert apply([service, block, exclusion, device, general]) == [service, block, exclusion, device, general]
assert apply([service, block, exclusion, llm]) == [service, block, exclusion, llm]
print("Podkop LLM priority patch: 4 regression scenarios passed")
