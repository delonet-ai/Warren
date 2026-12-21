#!/usr/bin/env python3
"""Сборка и проверка патча движка в Docker без SSH и изменения маршрутов хоста."""
import argparse
import datetime
import hashlib
import io
import json
import os
from pathlib import Path
import shutil
import subprocess
import tarfile
import urllib.request
import uuid

HERE = Path(__file__).resolve().parent
PROJECT = HERE.parents[1]
LOCK = PROJECT / 'docs/warren-next/lab/engine-patches.lock.json'


def sha(data):
    return hashlib.sha256(data).hexdigest()


def command(args, **kwargs):
    return subprocess.run(args, check=True, text=True, capture_output=True,
                          timeout=kwargs.pop('timeout', 60), **kwargs)


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument('--builder', required=True, help='Локальный Linux ARM64 Docker-образ Go или его content ID')
    parser.add_argument('--output-dir', required=True, help='Новый каталог внутри .warren-dev')
    options = parser.parse_args()
    work = Path(options.output_dir).resolve()
    if not work.is_relative_to(PROJECT / '.warren-dev'):
        raise ValueError('Артефакты должны находиться внутри .warren-dev')
    lock = json.loads(LOCK.read_text())
    if lock['scope'] != 'isolated-lab-only' or lock['version'] != 'v1.19.34-warren.2':
        raise ValueError('Неподдержанный lock-файл патча')
    for path, checksum in lock['inputs_sha256'].items():
        if sha((PROJECT / path).read_bytes()) != checksum:
            raise ValueError('Не совпал digest входного файла: ' + path)
    builder = json.loads(command(['docker', 'image', 'inspect', options.builder]).stdout)[0]
    if builder['Os'] != 'linux' or builder['Architecture'] != 'arm64':
        raise ValueError('Нужен builder Linux ARM64')
    version = command(['docker', 'run', '--rm', '--network=none', '--cap-drop=ALL',
                       '--security-opt=no-new-privileges', builder['Id'], 'go', 'version']).stdout.strip()
    if version.split()[2] != lock['go_version']:
        raise ValueError('Неверная версия Go builder: ' + version)
    work.mkdir(mode=0o700, parents=True, exist_ok=False)
    cached = PROJECT / '.warren-dev/mihomo-fakeip/upstream.tar.gz'
    if cached.exists():
        data = cached.read_bytes()
    else:
        with urllib.request.urlopen(lock['source_archive']['url'], timeout=45) as response:
            data = response.read(8 * 1024 * 1024 + 1)
    if len(data) > 8 * 1024 * 1024 or sha(data) != lock['source_archive']['sha256']:
        raise ValueError('Не совпал digest архива исходников')
    (work / 'source.tar.gz').write_bytes(data)
    context = work / 'context'
    context.mkdir()
    baseline = context / 'baseline'
    baseline.mkdir()
    prefix = 'mihomo-' + lock['source_commit'] + '/'
    total = 0
    with tarfile.open(fileobj=io.BytesIO(data), mode='r:gz') as archive:
        for entry in archive.getmembers():
            if entry.isdir() and entry.name == prefix.rstrip('/'):
                continue
            if not entry.name.startswith(prefix) or not (entry.isfile() or entry.isdir()):
                raise ValueError('Неподдержанная запись архива')
            relative = Path(entry.name[len(prefix):])
            if relative.is_absolute() or '..' in relative.parts:
                raise ValueError('Небезопасный путь внутри архива')
            target = baseline / relative
            if entry.isdir():
                target.mkdir(parents=True, exist_ok=True)
            else:
                total += entry.size
                if total > 64 * 1024 * 1024:
                    raise ValueError('Архив исходников превышает лимит')
                target.parent.mkdir(parents=True, exist_ok=True)
                target.write_bytes(archive.extractfile(entry).read())
                target.chmod(entry.mode & 0o755)
    patched = context / 'patched'
    shutil.copytree(baseline, patched)
    command(['git', '-C', str(patched), 'init', '--quiet'])
    for patch in [lock['patch'], lock['cache_patch']]:
        command(['git', '-C', str(patched), 'apply', '--check', str(PROJECT / patch)])
        command(['git', '-C', str(patched), 'apply', str(PROJECT / patch)])
    shutil.rmtree(patched / '.git')
    for source, destination in lock['test_fixtures'].items():
        for directory in [baseline, patched]:
            shutil.copyfile(PROJECT / source, directory / destination)
    for source, destination in lock['patched_test_fixtures'].items():
        shutil.copyfile(PROJECT / source, patched / destination)
    shutil.copyfile(HERE / 'build-patched.Dockerfile', context / 'Dockerfile')
    (context / '.dockerignore').write_text('**/.git\n')
    tag = 'warren-mihomo-builder:' + uuid.uuid4().hex[:12]
    container = 'warren-mihomo-extract-' + uuid.uuid4().hex[:12]
    command(['docker', 'tag', builder['Id'], tag])
    try:
        negative_log = work / 'baseline-build.log'
        print('Воспроизвожу ошибки на исходнике без патча…', flush=True)
        with negative_log.open('w') as output:
            baseline_run = subprocess.run(['docker', 'build', '--platform=linux/arm64', '--progress=plain',
                '--build-arg', 'WARREN_BUILDER=' + tag, '--target=baseline', str(context)],
                stdout=output, stderr=subprocess.STDOUT, timeout=600)
        negative = negative_log.read_text()
        expected = ['TestWarrenCrashFreshCache', 'TestWarrenCrashAfterCheckpoint',
                    'TestWarrenCrashAfterWrap', 'TestWarrenPersistentWriteFailure',
                    'TestWarrenFakeIPWriteFailureSERVFAIL']
        if baseline_run.returncode == 0 or not all('--- FAIL: ' + name in negative for name in expected):
            raise ValueError('Ожидаемые ошибки не воспроизведены; проверьте baseline-build.log')
        print('Собираю движок с патчем и запускаю offline tests/vet…', flush=True)
        image_file = work / 'image-id.txt'
        with (work / 'patched-build.log').open('w') as output:
            subprocess.run(['docker', 'build', '--platform=linux/arm64', '--progress=plain',
                '--build-arg', 'WARREN_BUILDER=' + tag, '--target=patched', '--iidfile', str(image_file), str(context)],
                stdout=output, stderr=subprocess.STDOUT, timeout=600, check=True)
        image = image_file.read_text().strip()
        command(['docker', 'create', '--name=' + container, '--network=none', image, '/out/mihomo', '-v'])
        command(['docker', 'cp', container + ':/out/mihomo', str(work / 'mihomo')])
        binary = work / 'mihomo'
        binary.chmod(0o755)
        info = command(['go', 'version', '-m', str(binary)]).stdout
        if not all(x in info for x in ['CGO_ENABLED=0', 'GOOS=linux', 'GOARCH=arm64']):
            raise ValueError('Неожиданные параметры сборки')
        (work / 'build-info.txt').write_text(info)
        report = {'checked_at': datetime.datetime.now(datetime.timezone.utc).isoformat(),
            'scope': 'isolated-lab-only', 'version': lock['version'], 'source_commit': lock['source_commit'],
            'source_archive_sha256': sha(data), 'patch_sha256': lock['inputs_sha256'][lock['patch']],
            'patches_sha256': {path: lock['inputs_sha256'][path] for path in [lock['patch'], lock['cache_patch']]},
            'builder_image_id': builder['Id'], 'go_version': version, 'image_id': image,
            'binary_sha256': sha(binary.read_bytes()), 'binary_size': binary.stat().st_size,
            'baseline_regressions_failed_as_expected': expected, 'patched_tests_and_vet': 'pass',
            'source_build_network': 'module download only; tests/vet/build RUN --network=none, GOPROXY=off',
            'runtime_host_mounts': False, 'go_module_dependency_added_to_warren': False}
        (work / 'report.json').write_text(json.dumps(report, ensure_ascii=False, indent=2) + '\n')
        print(json.dumps(report, ensure_ascii=False, indent=2))
    finally:
        subprocess.run(['docker', 'rm', '-f', container], capture_output=True, timeout=15)
        subprocess.run(['docker', 'image', 'rm', tag], capture_output=True, timeout=15)


if __name__ == '__main__':
    main()
