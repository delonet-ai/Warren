#!/usr/bin/env python3
"""Собрать локальный комплект Warren для чистого стенда R5S без доступа к роутеру."""
import argparse
import hashlib
import json
import os
from pathlib import Path
import shutil
import subprocess
import tempfile

ROOT = Path(__file__).resolve().parents[2]
DEV = ROOT / ".warren-dev"
# Select a subset of the existing installer manifest. Never copy an entire
# working directory: test records and real credentials live beside the engine.
SOURCES = (
    "lib/common.sh",
    "assets/expand-root.sh",
    "payload/warren-awg.init",
    "payload/warren-routing-engine.init",
    "payload/warren-routing-core.init",
    "payload/warren-routing-guard.init",
    "payload/warren-routing-firewall-stop",
)
UI = tuple("luci-app-warren2/" + name for name in (
    "acl.json", "menu.json", "panel.js", "panel.css", "luci.js", "rpc", "first.sh", "install-ui.sh"))
BINARIES = ("bin/warren-core", "bin/mihomo")
INSTALLER = Path(__file__).with_name("install.sh")
INPUT_FILES = frozenset(SOURCES + UI + BINARIES + ("install.sh",))
ROUTER_FILES = INPUT_FILES | {"manifest.json", "SHA256SUMS"}


def sha(path):
    h = hashlib.sha256()
    with path.open("rb") as f:
        for block in iter(lambda: f.read(1024 * 1024), b""):
            h.update(block)
    return h.hexdigest()


def require(ok, message):
    if not ok:
        raise ValueError(message)


def check_arm64(path):
    with path.open("rb") as f:
        header = f.read(20)
    require(header[:6] == b"\x7fELF\x02\x01" and header[18:20] == b"\xb7\x00",
            f"Нужен ELF64 ARM64 для {path.name}")


def source_hashes():
    manifest = subprocess.check_output(["sh", "tools/manifest.sh"], cwd=ROOT, text=True).splitlines()
    sums = {name: value for value, name in
            (line.split("  ", 1) for line in (ROOT / "SUMS.txt").read_text().splitlines())}
    for name in SOURCES:
        require(manifest.count(name) == 1 and sums.get(name) == sha(ROOT / name),
                f"Файл отсутствует в манифесте или изменён: {name}")
    return {**{name: sums[name] for name in SOURCES}, **{name: sha(ROOT / name) for name in UI}}


def check_contents(folder):
    actual = set()
    for path in folder.rglob("*"):
        require(not path.is_symlink(), "В комплекте обнаружена ссылка")
        if not path.is_dir():
            require(path.is_file(), "Недопустимый тип файла")
            actual.add(path.relative_to(folder).as_posix())
    require(actual == ROUTER_FILES, "Состав комплекта не совпадает с разрешённым")


def verify(folder, hashes):
    check_contents(folder)
    require(set(hashes) == INPUT_FILES,
            "Состав комплекта не совпадает с разрешённым")
    for name, digest in hashes.items():
        require(sha(folder / name) == digest, f"Ошибка SHA256: {name}")
    for name in BINARIES:
        check_arm64(folder / name)
    require((folder / "SHA256SUMS").read_text() == checksums(folder, hashes),
            "Контрольные суммы установщика не совпадают")


def checksums(folder, hashes):
    files = dict(hashes, **{"manifest.json": sha(folder / "manifest.json")})
    return "".join(f"{value}  {name}\n" for name, value in sorted(files.items()))


def check_in_docker(folder, env, xray):
    with tempfile.TemporaryDirectory(dir=folder.parent) as tmp:
        context = Path(tmp)
        shutil.copytree(folder / "bin", context / "bin")
        for profile in ("split", "home"):
            extra = ("lists/aitools.txt", "lists/personal-ai.txt") if profile == "home" else ()
            for name in ("binding.json", "routing.json", "lists/proxy.txt", "lists/direct.txt",
                         "lists/blocked.txt", "lists/proxy-ip.txt") + extra:
                target = context / "examples" / profile / name
                target.parent.mkdir(parents=True, exist_ok=True)
                shutil.copyfile(ROOT / "docs/warren-next/examples" / profile / name, target)
        examples = ROOT / "docs/warren-next/examples"
        (context / "examples/lists").mkdir(parents=True)
        for name in ("routing-policy.json", "lists/aitools.txt", "lists/blocked.txt",
                     "lists/direct.txt", "lists/general.txt"):
            shutil.copyfile(examples / name, context / "examples" / name)
        subprocess.run(["go", "test", "-c", "-trimpath", "-o", context / "check", "./lab"],
                       cwd=ROOT / "core", env=dict(env, GOOS="linux", GOARCH="arm64"), check=True)
        dockerfile = "FROM scratch\nCOPY bin /bin\nCOPY bin/warren-core /usr/libexec/warren-core\nCOPY examples /examples\nCOPY check /check\n"
        if xray:
            lock = json.loads((ROOT / "docs/warren-next/lab/engine.lock.json").read_text())
            shutil.copyfile(xray, context / "xray")
            require(sha(context / "xray") == lock["xray_fixture"]["binary_sha256"],
                    "Контрольная сумма тестового Xray не совпала")
            (context / "xray").chmod(0o700)
            subprocess.run(["go", "test", "-c", "-trimpath", "-o", context / "traffic", "./routing"],
                           cwd=ROOT / "core", env=dict(env, GOOS="linux", GOARCH="arm64"), check=True)
            dockerfile += "COPY traffic /traffic\nCOPY xray /inputs/xray\nCOPY bin/mihomo /inputs/mihomo\n"
        (context / "Dockerfile").write_text(dockerfile)
        image = subprocess.check_output([
            "docker", "build", "--quiet", "--network=none", "--platform=linux/arm64", context
        ], text=True, timeout=120).strip()
        isolated = [
            "docker", "run", "--rm", "--network=none", "--read-only", "--platform=linux/arm64",
            "--cap-drop=ALL", "--security-opt=no-new-privileges", "--pids-limit=128", "--memory=384m",
            "--tmpfs=/tmp:rw,nosuid,nodev,exec,size=160m,mode=0700",
        ]
        subprocess.run(isolated + ["--env=WARREN_CLEAN_LAB=1", image, "/check",
                                   "-test.run=^TestCleanBundle$", "-test.timeout=45s", "-test.v"],
                       check=True, timeout=60)
        if xray:
            for home, single in (("0", "0"), ("0", "1"), ("1", "0")):
                subprocess.run(isolated + ["--env=WARREN_ENGINE_LAB=1", "--env=WARREN_SPLIT_LAB=1",
                                           "--env=WARREN_HOME_LAB=" + home, "--env=WARREN_SINGLE_LAB=" + single,
                                           "--sysctl=net.ipv4.ip_unprivileged_port_start=0", image, "/traffic",
                                           "-test.run=^TestEngineGenerated$", "-test.timeout=60s", "-test.v"],
                               check=True, timeout=75)


def target_script(source, board):
    """Produce a kit for exactly one board. Never accept a caller-supplied board at install time."""
    require(board in ("r5s", "r5c"), "Неизвестная модель NanoPi")
    require(source.count("friendlyarm,nanopi-r5s") == 1, "Не найдена единственная проверка модели")
    return source.replace("friendlyarm,nanopi-r5s", "friendlyarm,nanopi-" + board).replace("R5S", board.upper())


def build(engine, output, docker, xray=None, board="r5s"):
    require(board in ("r5s", "r5c"), "Неизвестная модель NanoPi")
    output = output.resolve()
    require(output.is_relative_to(DEV) and output != DEV and not output.exists(),
            "Укажите новый каталог внутри .warren-dev")
    require(engine.is_file() and not engine.is_symlink(), "Укажите локальный бинарник mihomo")
    hashes = source_hashes()
    env = dict(os.environ, GOTOOLCHAIN="local", GOPROXY="off", GOSUMDB="off", GOWORK="off",
               GOENV="off", GOFLAGS="", CGO_ENABLED="0")
    for key in ("GOOS", "GOARCH"):
        env.pop(key, None)
    caps = json.loads(subprocess.check_output(
        ["go", "run", "./cmd/warren-core", "capabilities"], cwd=ROOT / "core", env=env))["data"]
    pin = caps["persistent_lab_engine"]
    require(caps["backend"] == "mihomo" and sha(engine) == pin["sha256"],
            "Бинарник mihomo не совпадает с версией, которую принимает Warren")
    output.parent.mkdir(parents=True, exist_ok=True)
    with tempfile.TemporaryDirectory(dir=output.parent) as tmp:
        folder = Path(tmp) / "bundle"
        for name in SOURCES + UI:
            target = folder / name
            target.parent.mkdir(parents=True, exist_ok=True)
            shutil.copyfile(ROOT / name, target)
        shutil.copyfile(INSTALLER, folder / "install.sh")
        for name in ("install.sh", "luci-app-warren2/first.sh", "luci-app-warren2/install-ui.sh"):
            script = folder / name
            script.write_text(target_script(script.read_text(), board))
            hashes[name] = sha(script)
        (folder / "bin").mkdir()
        subprocess.run(["go", "build", "-trimpath", "-buildvcs=false", "-o", folder / BINARIES[0],
                        "./cmd/warren-core"], check=True, cwd=ROOT / "core",
                       env=dict(env, GOOS="linux", GOARCH="arm64"))
        hashes[BINARIES[0]] = sha(folder / BINARIES[0])
        shutil.copyfile(engine, folder / BINARIES[1])
        hashes[BINARIES[1]] = pin["sha256"]
        for name in BINARIES:
            (folder / name).chmod(0o700)
        manifest = {
            "format": 2, "scope": "isolated-lab-only", "profile": "clean-split",
            "target": {"board": "friendlyarm,nanopi-" + board, "os": "linux", "arch": "arm64",
                       "openwrt": "25.12.7"},
            "core_version": caps["core_version"], "engine": pin,
            "required_packages": ["ip-full", "kmod-nft-tproxy"],
            "files_sha256": hashes,
        }
        (folder / "manifest.json").write_text(json.dumps(manifest, indent=2, sort_keys=True) + "\n")
        (folder / "SHA256SUMS").write_text(checksums(folder, hashes))
        verify(folder, hashes)
        if docker or xray:
            check_in_docker(folder, env, xray)
        folder.rename(output)
    print(f"Комплект для стенда собран в {output}")


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--board", choices=("r5s", "r5c"), default="r5s")
    parser.add_argument("--engine", type=Path, required=True)
    parser.add_argument("--output-dir", type=Path, required=True)
    parser.add_argument("--check-docker", action="store_true", help="Проверить пару ARM64 в изолированном Docker")
    parser.add_argument("--xray-fixture", type=Path, help="Дополнительно проверить сплит через локальный Xray в Docker")
    args = parser.parse_args()
    os.umask(0o077)
    try:
        build(args.engine, args.output_dir, args.check_docker, args.xray_fixture, args.board)
    except (OSError, ValueError, subprocess.SubprocessError) as exc:
        raise SystemExit(str(exc)) from None
