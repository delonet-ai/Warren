#!/usr/bin/env python3
"""Проверка настоящего compiler output в отдельном network=none контейнере."""
import datetime
import hashlib
import importlib.util
import json
import os
from pathlib import Path
import re
import shutil
import subprocess
import sys
import uuid

HERE = Path(__file__).resolve().parent
PROJECT = HERE.parents[1]
WORK = PROJECT / ".warren-dev/w1/engine"


def command(args, **kwargs):
    return subprocess.run(args, check=True, text=True, capture_output=True,
                          timeout=kwargs.pop("timeout", 180), **kwargs)


def main():
    spec = importlib.util.spec_from_file_location("warren_w0_lab", HERE / "run.py")
    upstream = importlib.util.module_from_spec(spec)
    spec.loader.exec_module(upstream)
    lock = json.loads(upstream.LOCK.read_text())
    if command(["go", "version"]).stdout.split()[2] != lock["lab_toolchain"]["go_version"]:
        raise ValueError("Нужен закреплённый Go 1.27.4")
    artifacts = upstream.verify(lock)
    upstream.verify(lock, fixture=True)
    context = WORK / "context"
    context.mkdir(parents=True, exist_ok=True)
    for name in ("mihomo", "xray"):
        shutil.copyfile(artifacts / name, context / name)
        (context / name).chmod(0o755)
    env = {**os.environ, "GOTOOLCHAIN": "local", "GOPROXY": "off", "GOSUMDB": "off",
           "GOWORK": "off", "CGO_ENABLED": "0", "GOOS": "linux", "GOARCH": "arm64"}
    command(["go", "test", "-c", "-o", str(context / "core-tests"), "./routing"],
            cwd=PROJECT / "core", env=env)
    shutil.copytree(PROJECT / "docs/warren-next/examples", context / "examples", dirs_exist_ok=True)
    dockerfile = """FROM scratch
COPY mihomo /inputs/mihomo
COPY xray /inputs/xray
COPY core-tests /inputs/core-tests
COPY examples /docs/warren-next/examples
WORKDIR /core/routing
ENTRYPOINT ["/inputs/core-tests", "-test.run=^TestEngineGenerated$", "-test.v"]
"""
    (context / "Dockerfile").write_text(dockerfile)
    iid = WORK / "image-id.txt"
    if iid.exists():
        iid.unlink()
    built = command(["docker", "build", "--network=none", "--platform=linux/arm64",
                     "--iidfile", str(iid), str(context)])
    (WORK / "build.log").write_text(built.stdout + built.stderr)
    image = iid.read_text().strip()
    name = "warren-core-w1-" + uuid.uuid4().hex[:12]
    args = ["docker", "run", "--rm", "--name=" + name, "--network=none", "--read-only",
            "--cap-drop=ALL", "--security-opt=no-new-privileges", "--pids-limit=128",
            "--memory=384m", "--cpus=2", "--tmpfs=/lab:rw,nosuid,nodev,size=64m,mode=0700",
            "--sysctl=net.ipv4.ip_unprivileged_port_start=0", "--env=TMPDIR=/lab",
            "--env=WARREN_ENGINE_LAB=1", image]
    print("Проверяю сгенерированный bundle: только loopback внутри Docker…", flush=True)
    try:
        run = subprocess.run(args, text=True, capture_output=True, timeout=120)
    finally:
        subprocess.run(["docker", "rm", "-f", name], text=True, capture_output=True, timeout=15)
    (WORK / "last-run.log").write_text(run.stdout + run.stderr)
    checks = [{"id": test, "result": status.lower()}
              for status, test in re.findall(r"^\s*--- (PASS|FAIL|SKIP): (TestEngineGenerated/\S+)", run.stdout, re.M)]
    report = {"schema_version": 1, "checked_at": datetime.datetime.now(datetime.timezone.utc).isoformat(),
              "scope": "compiler output via explicit HTTP inbound inside isolated Linux ARM64",
              "engine_version": lock["version"], "source_commit": lock["source_commit"],
              "engine_binary_sha256": lock["artifact"]["binary_sha256"],
              "xray_binary_sha256": lock["xray_fixture"]["binary_sha256"],
              "go_toolchain": lock["lab_toolchain"]["go_version"],
              "image_id": image, "passed": sum(x["result"] == "pass" for x in checks),
              "failed": sum(x["result"] == "fail" for x in checks), "checks": checks,
              "isolation": "network=none, read-only root, no host mounts/ports, cap-drop=ALL",
              "instrumentation": "exact generated YAML tested with -t; only loopback mixed-port added for traffic tests",
              "not_tested": ["LAN/TProxy/UDP/IPv6 path", "fw4/procd/cold boot guard", "production VPS/R5S"],
              "source_sha256": {str(p.relative_to(PROJECT)): hashlib.sha256(p.read_bytes()).hexdigest()
                                for p in sorted((PROJECT / "core").rglob("*.go"))
                                + sorted(p for p in (PROJECT / "docs/warren-next/examples").rglob("*") if p.is_file())
                                + [PROJECT / "core/go.mod", upstream.LOCK, HERE / "check-core.py"]}}
    (WORK / "last-report.json").write_text(json.dumps(report, ensure_ascii=False, indent=2) + "\n")
    print(json.dumps({"passed": report["passed"], "failed": report["failed"], "checks": checks}, ensure_ascii=False, indent=2))
    if run.returncode or not checks:
        print(run.stdout[-12000:])
        print(run.stderr[-1500:])
        return 1
    print("Отчёт: " + str(WORK / "last-report.json"))
    return 0


if __name__ == "__main__":
    try:
        sys.exit(main())
    except (ValueError, OSError, subprocess.SubprocessError) as exc:
        print("Лаборатория W1 остановлена: " + str(exc), file=sys.stderr)
        sys.exit(1)
