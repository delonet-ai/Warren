#!/usr/bin/env python3
"""Проверка закреплённого mihomo в Docker без внешней сети и доступа к сети хоста."""
import gzip
import hashlib
import json
import os
from pathlib import Path
import shutil
import subprocess
import sys
import urllib.request
import uuid
import io
import zipfile

HERE = Path(__file__).resolve().parent
PROJECT = HERE.parents[1]
LOCK = PROJECT / "docs/warren-next/lab/engine.lock.json"
WORK = PROJECT / ".warren-dev/mihomo-w0"


def sha(data):
    return hashlib.sha256(data).hexdigest()


def command(args, **kwargs):
    return subprocess.run(args, check=True, text=True, capture_output=True,
                          timeout=kwargs.pop("timeout", 120), **kwargs)


def verify(lock, fixture=False):
    artifact = lock["xray_fixture"] if fixture else lock["artifact"]
    path = WORK / "artifacts" / artifact["name"]
    path.parent.mkdir(parents=True, exist_ok=True)
    if not path.exists():
        print("Скачиваю закреплённый архив: " + artifact["name"], flush=True)
        # Бинарник не исполняется до проверки длины, SHA256 и Go build info.
        with urllib.request.urlopen(artifact["url"], timeout=45) as src:
            data = src.read(artifact["size"] + 1)
    else:
        data = path.read_bytes()
    if len(data) != artifact["size"] or sha(data) != artifact["sha256"]:
        raise ValueError("Размер или SHA256 архива mihomo не совпадает с lock-файлом")
    path.write_bytes(data)
    if fixture:
        with zipfile.ZipFile(io.BytesIO(data)) as archive:
            binary = archive.read("xray")
    else:
        binary = gzip.decompress(data)
    if len(binary) != artifact["binary_size"] or sha(binary) != artifact["binary_sha256"]:
        raise ValueError("Размер или SHA256 бинарника mihomo не совпадает с lock-файлом")
    engine = path.parent / ("xray" if fixture else "mihomo")
    engine.write_bytes(binary)
    engine.chmod(0o755)
    info = command(["go", "version", "-m", str(engine)]).stdout
    required = ["path\t" + (artifact["module_path"] if fixture else "github.com/metacubex/mihomo"),
                "GOOS=" + artifact["goos"], "GOARCH=" + artifact["goarch"],
                "CGO_ENABLED=" + artifact["cgo_enabled"]]
    if not fixture:
        required += ["vcs.revision=" + lock["source_commit"],
                     "vcs.modified=" + artifact["vcs_modified"]]
    if artifact["go_version"] not in info.splitlines()[0] or not all(s in info for s in required):
        raise ValueError("Build info mihomo не совпадает с lock-файлом")
    (WORK / ("xray-build-info.txt" if fixture else "build-info.txt")).write_text(info)
    return path.parent


def main():
    for tool in ("go", "docker"):
        if not shutil.which(tool):
            raise ValueError("Не найден инструмент: " + tool)
    lock = json.loads(LOCK.read_text())
    if lock["lock_version"] != 1 or lock["scope"] != "isolated-lab-only":
        raise ValueError("Неподдержанный lock-файл лаборатории")
    version = command(["go", "version"], env={**os.environ, "GOTOOLCHAIN": "local"}).stdout
    if version.split()[2] != lock["lab_toolchain"]["go_version"]:
        raise ValueError("Нужен закреплённый Go: " + lock["lab_toolchain"]["go_version"])
    command(["docker", "version", "--format", "{{.Server.Version}}"])
    artifacts = verify(lock)
    verify(lock, fixture=True)
    env = {**os.environ, "CGO_ENABLED": "0", "GOOS": "linux", "GOARCH": "arm64",
           "GOTOOLCHAIN": "local", "GOWORK": "off", "GOPROXY": "off", "GOFLAGS": ""}
    command(["go", "build", "-trimpath", "-o", str(artifacts / "probe"), str(HERE / "main.go")],
            env=env, timeout=180)
    (artifacts / ".dockerignore").write_text("*\n!mihomo\n!probe\n!xray\n")
    image_file = WORK / "image-id.txt"
    if image_file.exists():
        image_file.unlink()
    built = command(["docker", "build", "--network=none", "--platform=linux/arm64",
                     "--iidfile", str(image_file), "-f", str(HERE / "Dockerfile"), str(artifacts)],
                    timeout=180)
    (WORK / "build.log").write_text(built.stdout + built.stderr)
    image = image_file.read_text().strip()
    name = "warren-mihomo-w0-" + uuid.uuid4().hex[:12]
    args = ["docker", "run", "--rm", "--name=" + name, "--network=none", "--read-only",
            "--cap-drop=ALL", "--security-opt=no-new-privileges", "--pids-limit=128",
            "--memory=384m", "--cpus=2", "--tmpfs=/lab:rw,nosuid,nodev,size=64m,mode=0700", image]
    print("Проверяю mihomo: контейнер без внешней сети, портов и host mounts…", flush=True)
    try:
        run = subprocess.run(args, text=True, capture_output=True, timeout=120)
    finally:
        subprocess.run(["docker", "rm", "-f", name], text=True, capture_output=True, timeout=15)
    (WORK / "last-container-stderr.txt").write_text(run.stderr)
    report = json.loads(run.stdout)
    report["lock_sha256"] = sha(LOCK.read_bytes())
    report["probe_sha256"] = sha((HERE / "main.go").read_bytes())
    report["driver_sha256"] = sha(Path(__file__).read_bytes())
    report["lab_go_version"] = version.strip()
    report["engine_binary_sha256"] = lock["artifact"]["binary_sha256"]
    report["xray_fixture_binary_sha256"] = lock["xray_fixture"]["binary_sha256"]
    report["image_id"] = image
    report["source_commit"] = lock["source_commit"]
    (WORK / "last-report.json").write_text(json.dumps(report, ensure_ascii=False, indent=2) + "\n")
    for item in report["checks"]:
        print(("PASS " if item["passed"] else "FAIL ") + item["id"] + ": " + item["detail"])
    print(f"\nПройдено: {report['passed']}; ошибок: {report['failed']}")
    print("Отчёт: " + str(WORK / "last-report.json"))
    return 1 if run.returncode or report["failed"] else 0


if __name__ == "__main__":
    try:
        sys.exit(main())
    except (ValueError, OSError, subprocess.SubprocessError) as exc:
        # CalledProcessError не раскрывает stdout/stderr скачанного процесса в сообщении.
        print("Лаборатория остановлена: " + str(exc), file=sys.stderr)
        sys.exit(1)
