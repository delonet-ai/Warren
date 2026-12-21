#!/usr/bin/env python3
"""Сравнение исходного движка с патчем в scratch-контейнерах без сети."""
import argparse
import datetime
import hashlib
import importlib.util
import json
import os
from pathlib import Path
import shutil
import subprocess
import uuid

HERE = Path(__file__).resolve().parent
PROJECT = HERE.parents[1]


def command(args, **kwargs):
    return subprocess.run(args, check=True, text=True, capture_output=True,
                          timeout=kwargs.pop('timeout', 180), **kwargs)


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument('--patched-dir', required=True)
    parser.add_argument('--output-dir', required=True)
    options = parser.parse_args()
    patched = Path(options.patched_dir).resolve()
    build = json.loads((patched / 'report.json').read_text())
    binary = patched / 'mihomo'
    if build['version'] != 'v1.19.34-warren.2' or hashlib.sha256(binary.read_bytes()).hexdigest() != build['binary_sha256']:
        raise ValueError('Не совпал digest движка с патчем')
    spec = importlib.util.spec_from_file_location('warren_upstream_lab', HERE / 'run.py')
    upstream = importlib.util.module_from_spec(spec)
    spec.loader.exec_module(upstream)
    lock = json.loads(upstream.LOCK.read_text())
    official = upstream.verify(lock) / 'mihomo'
    if command(['go', 'version']).stdout.split()[2] != lock['lab_toolchain']['go_version']:
        raise ValueError('Нужна закреплённая версия Go для probe')
    work = Path(options.output_dir).resolve()
    if not work.is_relative_to(PROJECT / '.warren-dev'):
        raise ValueError('Артефакты должны находиться внутри .warren-dev')
    work.mkdir(mode=0o700, parents=True, exist_ok=False)
    env = {**os.environ, 'GOTOOLCHAIN': 'local', 'GOPROXY': 'off', 'GOSUMDB': 'off',
           'GOWORK': 'off', 'CGO_ENABLED': '0', 'GOOS': 'linux', 'GOARCH': 'arm64'}
    command(['go', 'build', '-trimpath', '-o', str(work / 'probe'), str(HERE / 'fakeip-crash.go')], env=env)
    report = {'checked_at': datetime.datetime.now(datetime.timezone.utc).isoformat(),
              'scope': 'isolated process restart, loopback HTTP inbounds; no LAN or TProxy claim',
              'source_commit': build['source_commit'], 'patch_sha256': build['patch_sha256'],
              'patches_sha256': build.get('patches_sha256', {}),
              'probe_sha256': hashlib.sha256((HERE / 'fakeip-crash.go').read_bytes()).hexdigest(), 'engines': {}}
    for name, engine, version in [('official', official, lock['version']), ('patched', binary, build['version'])]:
        context = work / name
        context.mkdir()
        shutil.copyfile(engine, context / 'mihomo')
        shutil.copyfile(work / 'probe', context / 'probe')
        (context / 'mihomo').chmod(0o755)
        (context / 'probe').chmod(0o755)
        (context / 'Dockerfile').write_text('FROM scratch\nCOPY mihomo /inputs/mihomo\nCOPY probe /inputs/probe\nENTRYPOINT ["/inputs/probe"]\n')
        image_file = context / 'image-id.txt'
        command(['docker', 'build', '--network=none', '--platform=linux/arm64', '--iidfile', str(image_file), str(context)])
        image = image_file.read_text().strip()
        container = 'warren-fakeip-' + uuid.uuid4().hex[:12]
        print('Проверяю ' + name + ' движок…', flush=True)
        try:
            run = subprocess.run(['docker', 'run', '--rm', '--name=' + container, '--network=none', '--read-only',
                '--cap-drop=ALL', '--security-opt=no-new-privileges', '--pids-limit=64', '--memory=384m', '--cpus=2',
                '--tmpfs=/lab:rw,nosuid,nodev,size=64m,mode=0700', image, version],
                capture_output=True, text=True, timeout=90)
        finally:
            subprocess.run(['docker', 'rm', '-f', container], capture_output=True, timeout=15)
        (context / 'stderr.log').write_text(run.stderr)
        if not run.stdout.strip():
            raise ValueError('Контейнер не вернул отчёт; проверьте ' + str(context / 'stderr.log'))
        data = json.loads(run.stdout)
        data['binary_sha256'] = hashlib.sha256(engine.read_bytes()).hexdigest()
        data['image_id'] = image
        report['engines'][name] = data
        (context / 'result.json').write_text(json.dumps(data, indent=2) + '\n')
        for check in data['checks']:
            print(('PASS ' if check['passed'] else 'FAIL ') + name + ': ' + check['id'] + ': ' + check['detail'])
        if name == 'official':
            failures = {c['id'] for c in data['checks'] if not c['passed']}
            controls = {'fresh-before-crash-a', 'fresh-before-crash-b', 'fresh-new-domain', 'checkpoint-new-domain'}
            successes = {c['id'] for c in data['checks'] if c['passed']}
            if not controls <= successes:
                raise ValueError('Положительные контроли исходного движка не прошли; результат регрессии не определён')
            if not {'fresh-cached-after-SIGKILL-a', 'fresh-no-address-reuse', 'checkpoint-no-address-reuse'} <= failures:
                raise ValueError('Исходный движок не воспроизвёл ожидаемые ошибки')
        elif run.returncode or data['failed']:
            raise ValueError('Движок с патчем не прошёл process regression')
    report['result'] = 'pass: official failures reproduced; patched process checks passed'
    (work / 'report.json').write_text(json.dumps(report, ensure_ascii=False, indent=2) + '\n')
    print('Отчёт: ' + str(work / 'report.json'))


if __name__ == '__main__':
    main()
