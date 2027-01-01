#!/usr/bin/env python3
"""Собрать установщик Warren для OpenWrt на NanoPi R5S."""
import argparse
import hashlib
import json
import os
from pathlib import Path
import shutil
import tarfile
import tempfile

from build_clean import DEV, ROUTER_FILES, build, check_contents, require, sha, verify, target_script


def router_installer(kit, output, board="r5s"):
    """Archive explicit files only. Also used with synthetic executables in the BusyBox lab."""
    check_contents(kit)
    archive = output / "kit.tgz"
    with tarfile.open(archive, "w:gz", format=tarfile.USTAR_FORMAT) as tar:
        for name in sorted(ROUTER_FILES):
            tar.add(kit / name, arcname=name, recursive=False)
    header = Path(__file__).with_name("router-header.sh").read_text()
    header = target_script(header, board)
    header = header.replace("@BYTES@", str(archive.stat().st_size)).replace("@SHA@", sha(archive))
    target = output / "warren.run"
    with target.open("xb") as stream, archive.open("rb") as source:
        stream.write(header.encode())
        shutil.copyfileobj(source, stream)
    archive.unlink()
    target.with_suffix(".run.sha256").write_text(f"{sha(target)}  {target.name}\n")


def verify_release(output, kit):
    require({p.name for p in output.iterdir()} == {"warren.run", "warren.run.sha256"},
            "В поставке допустимы только установщик OpenWrt и контрольная сумма")
    target = output / "warren.run"
    require((output / "warren.run.sha256").read_text() == f"{sha(target)}  warren.run\n",
            "Неверная сумма установщика")
    with target.open("rb") as stream:
        # Read the appended archive as the router will, without running shell commands.
        prefix = stream.read(16384)
        offset = prefix.find(b"\x1f\x8b\x08")
        require(offset > 0 and prefix.startswith(b"#!/bin/sh\n"), "Не найден архив установщика")
        stream.seek(offset)
        with tarfile.open(fileobj=stream, mode="r|gz") as tar:
            seen = set()
            for member in tar:
                name = member.name
                require(member.isfile() and name in ROUTER_FILES and name not in seen,
                        "Непредусмотренное содержимое установщика")
                seen.add(name)
                h = hashlib.sha256()
                with tar.extractfile(member) as data:
                    for block in iter(lambda: data.read(1024 * 1024), b""):
                        h.update(block)
                require(h.hexdigest() == sha(kit / name), f"При упаковке изменился {name}")
            require(seen == ROUTER_FILES, "Неполный комплект OpenWrt")


def bundle(args):
    dest = args.output_dir.resolve()
    require(dest.is_relative_to(DEV) and dest != DEV and not dest.exists(), "Нужен новый каталог в .warren-dev")
    dest.parent.mkdir(parents=True, exist_ok=True)
    with tempfile.TemporaryDirectory(dir=dest.parent) as temp:
        kit = Path(temp) / "kit"
        build(args.engine, kit, True, args.xray_fixture, args.board)
        verify(kit, json.loads((kit / "manifest.json").read_bytes())["files_sha256"])
        output = Path(temp) / "release"
        output.mkdir()
        router_installer(kit, output, args.board)
        verify_release(output, kit)
        output.rename(dest)
        print("Проверен установщик OpenWrt", dest / "warren.run")


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--board", choices=("r5s", "r5c"), default="r5s")
    for name in ("engine", "xray-fixture", "output-dir"):
        parser.add_argument("--" + name, type=Path, required=True)
    os.umask(0o077)
    bundle(parser.parse_args())
