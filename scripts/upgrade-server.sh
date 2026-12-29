#!/usr/bin/env bash
# Update a running LinkLAN HTTPS deployment. No client, site or gateway replacement.
set -euo pipefail
umask 077
version=0.8.0
sha=62721129c68a15b6ae40aa3ad17926c8bd765098fd916518acbc1f6ea1094f2c
host=${LINKLAN_HOST:-linklan.lknet.ru}
port=${LINKLAN_PORT:-8191}
fail() { echo "$*" >&2; exit 1; }
cd -P "${LINKLAN_PROJECT_DIR:-/root/LinkLAN}"
project=$PWD
[[ -f .env && -f compose.yml && ! -L compose.yml ]] || fail 'Нужны рабочие .env и compose.yml.'
exec 9<.
flock -n 9 || fail 'Обновление уже выполняется.'

# Do not guess overrides from files on disk. Older hosts often have BOTH
# compose.api.yml and compose.api-8191.yml, and an optional admin overlay.
api=$(docker ps -q --filter label=com.docker.compose.service=api \
    --filter "label=com.docker.compose.project.working_dir=$project")
[[ -n $api && $api != *$'\n'* ]] || fail "В $project не найден единственный работающий API."
name=$(docker inspect -f '{{index .Config.Labels "com.docker.compose.project"}}' "$api")
configs=$(docker inspect -f '{{index .Config.Labels "com.docker.compose.project.config_files"}}' "$api")
IFS=, read -ra paths <<< "$configs"
[[ ${paths[0]} == "$project/compose.yml" ]] || fail 'Неизвестный базовый файл Compose.'
stack=(docker compose -p "$name" --project-directory "$project")
for path in "${paths[@]}"; do
    [[ -f $path ]] || fail "Отсутствует $path"
    stack+=(-f "$path")
done
compose() { "${stack[@]}" "$@"; }
compose config --quiet
for service in postgres redis api relay; do
    [[ -n $(compose ps -q --status running "$service") ]] || fail "Сервис $service не запущен."
done
items=(cmd/server cmd/relay internal/{auth,backend,model,protocol,relay,stun}
       vendor go.mod go.sum release-version Dockerfile.server docs/THIRD_PARTY_NOTICES.txt)
for item in "${items[@]}"; do
    [[ ! -L ${item%%/*} && ! -L $item ]] || fail "Символическая ссылка в пути $item"
done
health() {
    curl -fsS --noproxy '*' --max-time 6 --resolve "$host:$port:127.0.0.1" \
        "https://$host:$port/api/health"
}
current=$(health)
python3 - "$current" "$version" <<'PY'
import json, sys
data = json.loads(sys.argv[1])
def version(s):
    return tuple(map(int, s.split('.')))
if data.get('status') != 'ok' or version(data['version']) > version(sys.argv[2]):
    raise SystemExit('API недоступен или уже работает на более новой версии.')
print('LinkLAN', data['version'], '→', sys.argv[2])
PY

backup=$(mktemp -d "$project-backup-$version-XXXXXXXX")
echo "Резервная копия: $backup"
archive="LinkLAN-source-v$version.zip"
curl -fLsS --retry 3 --connect-timeout 15 \
    "https://github.com/andluk87/linklan/releases/download/v$version/$archive" -o "$backup/$archive"
printf '%s  %s\n' "$sha" "$backup/$archive" | sha256sum -c -
python3 -m zipfile -e "$backup/$archive" "$backup/src"
src=$backup/src/LinkLAN
[[ $(cat "$src/release-version") == "$version" ]] || fail 'Ошибка версии архива.'

# Build from clean sources, without uploading production secrets to the builder.
# This transient override is never used to create containers.
python3 - "$src" > "$backup/build.json" <<'PY'
import json, sys
print(json.dumps({'services': {s: {'build': {'context': sys.argv[1]}} for s in ('api', 'relay')}}))
PY
compose -f "$backup/build.json" build api relay

compose exec -T postgres sh -ec 'exec pg_dump -U "$POSTGRES_USER" -d "$POSTGRES_DB"' \
    | gzip > "$backup/database.sql.gz"
gzip -t "$backup/database.sql.gz"
tar --exclude=./.git --exclude=./web/downloads --exclude=./releases \
    -czf "$backup/project.tar.gz" .

# Add only the missing setting in the stock API environment. Keep every
# existing key, comment, host port, admin override and custom relay address.
internal_address() {
    compose config --format json | python3 -c \
        'import json,sys; print(json.load(sys.stdin)["services"]["api"]["environment"].get("RELAY_INTERNAL_ADDRESS") or "")'
}
address=$(internal_address)
if [[ -z $address ]]; then
    cp -p compose.yml "$backup/compose.new.yml"
    python3 - "$backup/compose.new.yml" <<'PY'
from pathlib import Path
import re, sys
p = Path(sys.argv[1])
data = p.read_bytes()
matches = list(re.finditer(rb'(?m)^  api:\r?\n(?:    [^\n]*\n)*?    environment:\r?\n(?=      [A-Z_]+:)', data))
if len(matches) != 1 or re.search(rb'(?m)^      RELAY_INTERNAL_ADDRESS:', data):
    raise SystemExit('Добавьте RELAY_INTERNAL_ADDRESS в services.api.environment вручную и повторите.')
i = matches[0].end()
newline = b'\r\n' if data[i-2:i] == b'\r\n' else b'\n'
p.write_bytes(data[:i] + b'      RELAY_INTERNAL_ADDRESS: relay:51820' + newline + data[i:])
PY
    cp -p compose.yml "$backup/compose.original.yml"
    mv "$backup/compose.new.yml" compose.yml
    if ! address=$(internal_address) || [[ $address != relay:51820 ]]; then
        mv "$backup/compose.original.yml" compose.yml
        fail 'Не удалось настроить relay. Исходный compose.yml восстановлен.'
    fi
fi

# Keep subsequent local rebuilds consistent with the server images. Do not
# install the historical upgrade script shipped inside the 0.8.0 source ZIP.
for item in "${items[@]}"; do
    mkdir -p "$(dirname "$item")" "$backup/previous/$(dirname "$item")"
    if [[ -e $item ]]; then mv "$item" "$backup/previous/$item"; fi
    mv "$src/$item" "$item"
done
compose up -d --no-deps --no-build api relay
# The stock Redis Alpine image includes wget and shares the backend network.
# Check the relay's own Redis-backed health endpoint without publishing 9091.
for attempt in {1..30}; do
    if response=$(health 2>"$backup/health-error.txt") && \
        python3 -c 'import json,sys; d=json.loads(sys.argv[1]); sys.exit(d.get("version")!=sys.argv[2] or d.get("status")!="ok")' "$response" "$version" && \
        [[ $(compose exec -T redis wget -Y off -qO- -T 3 http://relay:9091/health) == ok ]]; then
        echo "$response"
        echo "LinkLAN $version обновлён. Резервная копия: $backup"
        exit 0
    fi
    sleep 2
done
cat "$backup/health-error.txt" >&2
fail "Проверка API или relay не прошла. Проверьте логи. Резервная копия: $backup"
