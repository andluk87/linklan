#!/usr/bin/env python3
"""Move a stock LinkLAN Compose deployment to disposable Redis storage."""
import json
import os
from pathlib import Path
import shutil
import subprocess
import sys
import tempfile
import time

IMAGE = 'redis:7.4-alpine'
CHECK = 'redis-cli --raw ping | grep -qx PONG'
OLD = ['redis-server', '--appendonly', 'yes']
NEW = ['redis-server', '--appendonly', 'no', '--save', '']
LABEL = 'com.docker.compose.'


def require(ok, message):
    if not ok:
        raise SystemExit(message)


def patch(data):
    # Only replace lines in the shipped Redis service. Never serialize the
    # interpolated Compose model: it contains passwords and local overrides.
    eol = b'\r\n' if b'\r\n' in data else b'\n'
    lines = data.split(eol)
    require(lines.count(b'  redis:') == 1, 'Не найден штатный блок Redis.')
    start = lines.index(b'  redis:') + 1
    end = next((i for i in range(start, len(lines)) if lines[i].strip()
                and not lines[i].startswith(b'    ')), len(lines))
    block = lines[start:end]
    tail = b', --requirepass, "${REDIS_PASSWORD:?Run scripts/init-env.py}"]'
    old = b'    command: [redis-server, --appendonly, "yes"' + tail
    new = b'    command: [redis-server, --appendonly, "no", --save, ""' + tail
    if new in block:
        return data
    for before, after in (
        (old, new),
        (b'    volumes: [redis-data:/data]', b'    tmpfs: [/data]'),
        (b'      test: [CMD, redis-cli, ping]', f'      test: [CMD-SHELL, "{CHECK}"]'.encode()),
    ):
        require(block.count(before) == 1, 'Нестандартный Redis. Сверьте compose.yml вручную.')
        block[block.index(before)] = after
    lines[start:end] = block
    if lines.count(b'  redis-data: {}') == 1:
        lines.remove(b'  redis-data: {}')
    return eol.join(lines)


def run(*args, **kwargs):
    return subprocess.check_output(args, **kwargs).decode().strip()


def containers(project):
    ids = run('docker', 'ps', '-aq', '--filter', f'label={LABEL}project.working_dir={project}').split()
    require(ids, f'В {project} не найдены контейнеры Compose.')
    found = {}
    for c in json.loads(run('docker', 'inspect', *ids)):
        labels = c['Config']['Labels']
        service = labels[LABEL + 'service']
        if service in ('api', 'relay', 'postgres', 'redis') and labels.get(LABEL + 'oneoff') != 'True':
            require(service not in found, f'Обнаружено несколько контейнеров {service}.')
            found[service] = c
    require({'api', 'relay', 'postgres'} <= found.keys(), 'Нужны контейнеры API, relay и PostgreSQL.')
    require(found['postgres']['State']['Status'] == 'running', 'Сначала запустите PostgreSQL.')
    return found


def validate(model, live):
    services = model['services']
    redis = services['redis']
    password = redis['environment'].get('REDISCLI_AUTH')
    auth = ['--requirepass', password]
    require(password and redis['image'] == IMAGE and not redis.get('entrypoint')
            and redis['command'] == NEW + auth and redis.get('tmpfs') == ['/data']
            and not redis.get('volumes') and not redis.get('ports') and not redis.get('volumes_from')
            and set(redis.get('networks', {})) == {'backend'}
            and redis['restart'] == 'unless-stopped'
            and redis['healthcheck']['test'] == ['CMD-SHELL', CHECK],
            'Конфигурация Redis переопределена. Проверьте файлы Compose.')
    for service in ('api', 'relay'):
        url = f'redis://:{password}@redis:6379/0'
        require(services[service]['environment'].get('REDIS_URL') == url
                and 'REDIS_URL=' + url in live[service]['Config']['Env'],
                f'Настройки Redis в {service} не совпадают с Compose.')
    current = live.get('redis')
    if not current:
        return False  # Resume an interrupted container replacement.
    config = current['Config']
    require(config['Image'] == IMAGE and config['Cmd'] in (OLD + auth, NEW + auth)
            and not current['HostConfig']['PortBindings'], 'Обнаружен нестандартный контейнер Redis.')
    if config['Cmd'] == OLD + auth:
        mounts = current['Mounts']
        require(len(mounts) == 1 and mounts[0]['Type'] == 'volume' and mounts[0]['Destination'] == '/data'
                and mounts[0]['Name'] == model['name'] + '_redis-data', 'Нестандартный том Redis.')
        print('Старый том сохранится отдельно:', mounts[0]['Name'])
        return False
    return (current['State']['Status'] == 'running' and '/data' in (current['HostConfig'].get('Tmpfs') or {})
            and not any(m['Destination'] == '/data' and m['Type'] != 'tmpfs' for m in current['Mounts'])
            and config.get('Healthcheck', {}).get('Test') == ['CMD-SHELL', CHECK]
            and current['HostConfig']['RestartPolicy']['Name'] == 'unless-stopped')


def wait_healthy(compose):
    rid = run(*compose, 'ps', '-aq', 'redis')
    for _ in range(45):
        if run('docker', 'inspect', '-f', '{{.State.Health.Status}}', rid) == 'healthy':
            break
        time.sleep(1)
    else:
        raise SystemExit('Redis не стал healthy за 45 секунд. Проверьте docker logs.')
    mounts = json.loads(run('docker', 'inspect', '-f', '{{json .Mounts}}', rid))
    require(not any(m['Destination'] == '/data' and m['Type'] != 'tmpfs' for m in mounts),
            'Старый том Redis всё ещё подключён.')
    cmd = ['docker', 'exec', rid]
    settings = json.loads(run(*cmd, 'redis-cli', '--json', 'CONFIG', 'GET', 'appendonly', 'save'))
    require(settings == {'appendonly': 'no', 'save': ''} and
            any(line.split()[1:3] == ['/data', 'tmpfs'] for line in run(*cmd, 'cat', '/proc/mounts').splitlines()),
            'Не удалось подтвердить отключение сохранения Redis на диск.')
    print('Redis healthy, appendonly=no, save="", /data на tmpfs.')
    return cmd


def check_services(cmd, https):
    host = os.getenv('LINKLAN_HOST', 'linklan.lknet.ru')
    port = os.getenv('LINKLAN_PORT', '8191')
    wget = cmd + ['wget', '-Y', 'off', '-qO-', '-T', '3']
    api = (['curl', '-fsS', '--max-time', '6', '--noproxy', '*', '--resolve', f'{host}:{port}:127.0.0.1',
            f'https://{host}:{port}/api/health'] if https else wget + ['http://api:8080/health'])
    for _ in range(20):
        try:
            status = json.loads(run(*api, stderr=subprocess.DEVNULL))
            if (status.get('status') == 'ok' and
                    run(*wget, 'http://relay:9091/health', stderr=subprocess.DEVNULL) == 'ok'):
                print('LinkLAN', status.get('version'), 'API OK, relay OK')
                return
        except (subprocess.CalledProcessError, ValueError):
            pass
        time.sleep(1)
    raise SystemExit('Проверка API или relay не прошла. Проверьте адрес, сертификат и журналы контейнеров.')


def migrate():
    project = Path.cwd()
    path = project / 'compose.yml'
    require(path.is_file() and not path.is_symlink() and Path('.env').is_file(), 'Нужны .env и compose.yml.')
    live = containers(project)
    labels = live['api']['Config']['Labels']
    name = labels[LABEL + 'project']
    paths = labels[LABEL + 'project.config_files'].split(',')
    require(paths[0] == str(path) and all(Path(f).is_file() for f in paths)
            and all(c['Config']['Labels'][LABEL + 'project'] == name for c in live.values()),
            'Проверьте имя проекта и набор файлов Compose.')
    compose = ['docker', 'compose', '-p', name, '--project-directory', str(project)]
    for f in paths:
        compose.extend(['-f', f])
    data = path.read_bytes()
    proposed = patch(data)
    # Validate the merged configuration, including all host overrides, before
    # writing any file. Read the candidate base from stdin in the same directory.
    candidate = compose.copy()
    candidate[candidate.index('-f') + 1] = '-'
    model = json.loads(run(*candidate, 'config', '--format', 'json', input=proposed))
    if 'redis' not in live:
        require(not run(*compose, 'ps', '-aq', 'redis'), 'Найден Redis из другого каталога.')
    ready = validate(model, live)
    if not ready:
        run('docker', 'image', 'inspect', '-f', '{{.Id}}', IMAGE)
    if proposed != data:
        backup = Path(tempfile.mkdtemp(dir=project.parent, prefix=project.name + '-redis-backup-'))
        shutil.copy2(path, backup / path.name)
        print('Резервная копия:', backup / path.name)
        with tempfile.NamedTemporaryFile(dir=project, delete=False) as tmp:
            tmp.write(proposed)
            tmp.flush()
            os.fsync(tmp.fileno())
        shutil.copymode(path, tmp.name)
        os.replace(tmp.name, path)
    if not ready:
        print('Переключаю Redis. Возможен короткий перерыв VPN.', flush=True)
        # Compose can inherit the previous named mount at the Redis image's
        # VOLUME /data even when the new service declares a tmpfs there.
        subprocess.run(compose + ['up', '-d', '--no-deps', '--no-build', '--pull', 'never',
                                  '--force-recreate', '--renew-anon-volumes', 'redis'], check=True,
                       env=dict(os.environ, COMPOSE_REMOVE_ORPHANS='false'))
    cmd = wait_healthy(compose)
    restart = [live[s]['Id'] for s in ('api', 'relay')
               if not ready or live[s]['State']['Status'] in ('restarting', 'exited')]
    if restart:
        run('docker', 'restart', *restart)
    check_services(cmd, 'api-gateway' in model['services'] or 'LINKLAN_HOST' in os.environ)


if __name__ == '__main__':
    import fcntl

    os.umask(0o077)
    try:
        os.chdir(os.getenv('LINKLAN_PROJECT_DIR', '/root/LinkLAN'))
        lock = os.open('.', os.O_RDONLY)
        fcntl.flock(lock, fcntl.LOCK_EX | fcntl.LOCK_NB)
        migrate()
    except BlockingIOError:
        sys.exit('Обновление уже выполняется.')
    except (OSError, KeyError, ValueError, subprocess.CalledProcessError) as error:
        sys.exit(f'Ошибка обновления Redis: {error}')
