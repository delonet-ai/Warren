#!/usr/bin/env python3
"""Подготовить локальный импорт chatgpt-voice.json для split edit, без SSH и сетевых запросов."""
import argparse
import datetime as dt
import hashlib
import ipaddress
import json
import os
from pathlib import Path
import re
import tempfile

SOURCE = "https://openai.com/chatgpt-voice.json"
LIMIT = 1 << 20


def require(ok, message):
    if not ok:
        raise ValueError(message)


def unique(items):
    obj = dict(items)
    require(len(obj) == len(items), "Повтор ключа JSON")
    return obj


def parse(raw, digest, max_hours, now):
    require(0 < len(raw) <= LIMIT, "Пустой или слишком большой снимок")
    require(hashlib.sha256(raw).hexdigest() == digest, "SHA-256 источника не совпал")
    try:
        doc = json.loads(raw.decode("utf-8"), object_pairs_hook=unique)
        require(isinstance(doc, dict) and set(doc) == {"creationTime", "prefixes"}, "Неизвестная схема")
        stamp = doc["creationTime"]
        require(isinstance(stamp, str), "Нет даты")
        published = dt.datetime.fromisoformat(stamp.replace("Z", "+00:00"))
        require(published.tzinfo is not None, "Не задан часовой пояс")
    except (ValueError, RecursionError) as exc:
        raise ValueError("Неверный JSON, схема или дата публикации") from exc
    age = (now - published).total_seconds()
    require(1 <= max_hours <= 8760 and 0 <= age <= max_hours * 3600,
            "Снимок из будущего или старше заданного предела")
    rows = doc["prefixes"]
    require(isinstance(rows, list) and rows, "Отсутствуют префиксы")
    addresses = set()
    for row in rows:
        require(isinstance(row, dict) and set(row) == {"ipv4Prefix"} and
                isinstance(row["ipv4Prefix"], str), "Неизвестный тип префикса")
        try:
            network = ipaddress.IPv4Network(row["ipv4Prefix"])
        except ValueError as exc:
            raise ValueError("Неверный IPv4 CIDR") from exc
        # The observed feed contains individual hosts. Do not silently widen
        # the priority policy on a change of feed semantics.
        ip = network.network_address
        require(str(network) == row["ipv4Prefix"] and network.prefixlen == 32 and
                ip.is_global and not ip.is_multicast and not ip.is_reserved and network not in addresses,
                "Нужны уникальные публичные IPv4 /32")
        addresses.add(network)
    data = "".join(f"{item}\n" for item in sorted(addresses)).encode()
    return data, published.astimezone(dt.timezone.utc).isoformat(), int(age)


def prepare(source, output, digest, candidate, max_hours, now):
    require(source.is_file() and not source.is_symlink(), "Нужен обычный файл снимка")
    require(re.fullmatch("[0-9a-f]{64}", candidate), "Нужен хеш текущего плана")
    require(not output.exists() and not output.is_symlink(), "Нужен новый каталог")
    with source.open("rb") as f:
        data, published, age = parse(f.read(LIMIT + 1), digest, max_hours, now)
    spec = {"file": "voice.txt", "sha256": hashlib.sha256(data).hexdigest(),
            "published_at": published, "max_age_hours": max_hours}
    changes = {"version": 1, "expected_candidate_hash": candidate,
               "lists": [{"id": "voice-ip", "import": spec}]}
    report = {"source": SOURCE, "source_sha256": digest, "published_at": published,
              "age_seconds": age, "count": data.count(b"\n"), "snapshot_sha256": spec["sha256"]}
    with tempfile.TemporaryDirectory(dir=output.parent) as tmp:
        folder = Path(tmp) / "import"
        folder.mkdir(mode=0o700)
        for name, content in (("voice.txt", data), ("changes.json", json.dumps(changes, indent=2).encode()),
                              ("source.json", json.dumps(report, indent=2).encode())):
            with (folder / name).open("xb") as f:
                os.fchmod(f.fileno(), 0o600)
                f.write(content)
                f.flush()
                os.fsync(f.fileno())
        folder.rename(output)
    return report


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--source", type=Path, required=True)
    parser.add_argument("--sha256", required=True)
    parser.add_argument("--candidate-hash", required=True)
    parser.add_argument("--max-age-hours", type=int, required=True)
    parser.add_argument("--output-dir", type=Path, required=True)
    args = parser.parse_args()
    os.umask(0o077)
    try:
        print(json.dumps(prepare(args.source, args.output_dir, args.sha256, args.candidate_hash,
                                 args.max_age_hours, dt.datetime.now(dt.timezone.utc)), indent=2))
    except ValueError as error:
        raise SystemExit(str(error)) from None
    except OSError:
        raise SystemExit("Ошибка доступа к снимку или каталогу. Активный профиль не изменялся.") from None
