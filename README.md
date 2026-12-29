# LinkLAN 0.7.6

В Windows-клиенте стали компактнее главное окно, меню и диалоги. IP-адреса
выровнены в отдельной колонке. Клавиша F1 открывает документацию.
[Как обновить клиент](docs/UPGRADE-0.7.6.md). Сервер 0.7.5 обновлять не требуется.

Статусы заявок, блокировки и сохранение активного VPN при изменениях в другой
сети описаны в [инструкции для 0.7.5](docs/UPGRADE-0.7.5.md).

Значки связи: крестик отделён от полосок — [0.7.4](docs/UI-0.7.4.md).

Компактная компоновка с исправлением старой сохранённой ширины: [0.7.3](docs/UI-0.7.3.md).

Карточки сетей и строки компьютеров — [0.7.2](docs/UI-0.7.2.md).

Уточнение интерфейса по видеозаписям: [обзор 0.7.1](docs/UI-0.7.1.md).

Оболочка C# / WPF с сохранением Go-движка и профиля: [обзор и обновление 0.7.0](docs/UI-0.7.0.md).
Трей, автозагрузка и вход в админку по токену сохранены. Админке нужен API 0.5.0+: [инструкция сервера](docs/UPGRADE-0.5.0.md).
Клиент совместим с сервером 0.2.5; обновлять сервер для изменения интерфейса не требуется.

Автоматическая сборка, выпуск версий и режим API на 8191 без сайта: [docs/RELEASES.md](docs/RELEASES.md).
Исходная база этого выпуска — 0.2.1; готовый EXE 0.2.2 не содержит исходников.

Тестовый MVP виртуальной IPv4 LAN по приложенному ТЗ. Веб работает на **8191/TCP**.
Сервер и relay написаны на Go. Windows-клиент — C# / WPF + Go-движок + Wintun.
**Windows x64 пакет собирается в Linux Docker**: .NET SDK 10.0.404 публикует WPF с Windows runtime, Go 1.26.8 собирает движок без CGO. Проверка окон выполняется в Windows CI.
Go-зависимости включены в `vendor`. Docker компилирует с `-mod=vendor` и
отключённой сетью; этапа `go mod download` нет. Для скачивания базовых Docker
образов, системных пакетов сборщика клиента и Wintun интернет всё ещё нужен.

В клиенте больше нет регистрации и формы входа: при первом запуске укажите
домен сервера. Устройство получает доступ автоматически по своему сохранённому
ключу. Окно нового профиля — 324 × 434 при масштабе 100%, минимум 250 × 350.
При обновлении с 0.7.5 сохраняются размеры окна и выбранная тема. Доступны светлая, тёмная и тема Windows.
Свой ПК и его IP показаны в верхней панели; в списке остаются другие участники.
Слева от них расположены четыре палочки: доступность и задержка настоящего ICMP
через виртуальную сеть. Доступ через брандмауэр можно разрешить в меню «Система».
VPN-клиент сохраняет совместимость с API 0.2.0+.
Инструкция по обновлению — [docs/UPGRADE-0.7.6.md](docs/UPGRADE-0.7.6.md).

VPN-часть остаётся тестовым MVP: реальная работа
Wintun, разных NAT, Docker-стека и целевая производительность ещё требуют
испытаний. Статус функций — в docs/SCOPE.md; план проверки — в docs/ACCEPTANCE.md.

## Быстрый запуск

Нужны Docker Engine/Compose v2 с Linux-контейнерами и Python 3 для
подготовительных скриптов. В полном архиве в releases лежит готовый клиент ZIP.
В архиве только исходников сначала выполните [сборку клиента](#сборка-клиента-в-docker).

~~~bash
python3 scripts/init-env.py
# В .env укажите адрес доступного всем клиентам IPv4-сервера:
# RELAY_PUBLIC_ADDRESS=vpn.example.com:51820
# STUN_PUBLIC_ADDRESS=vpn.example.com:3478
python3 scripts/publish-downloads.py
python3 scripts/package-update.py
docker compose up -d --build
~~~

Локальный лендинг: http://localhost:8191. API: http://localhost:8191/api.
Вход в панель администратора по токену описан ниже.
Откройте 3478/UDP, 51820/UDP и 8191/TCP в firewall сервера. Если сервер за NAT,
настройте перенаправление этих портов на Docker-host.

Если порт 3478 уже занят, например coturn, задайте в `.env`
`STUN_HOST_PORT=13478` и `STUN_PUBLIC_ADDRESS=vpn.example.com:13478`.
Внутри контейнера STUN продолжает слушать 3478. Для внешнего relay-порта есть
`RELAY_HOST_PORT`; при его изменении также обновите `RELAY_PUBLIC_ADDRESS`.
После изменения выполните `docker compose -f compose.yml up -d api relay web`
(для HTTPS добавьте `-f compose.tls.yml`). Откройте выбранные UDP-порты в firewall.
Подробности и проверка: [docs/PORTS.md](docs/PORTS.md).

Для интернета используйте сертификат доверенного CA на ваш домен:

~~~bash
mkdir -p deploy/certs
# deploy/certs/server.crt — full chain; deploy/certs/server.key — private key
docker compose -f compose.yml -f compose.tls.yml up -d --build
~~~

TLS 1.3 слушает внутри контейнера на 80, опубликованном как **8191**.
Адрес клиента: https://vpn.example.com:8191. Сертификат должен соответствовать
домену. Закрытый ключ сертификата не включайте в исходники/публичные архивы.

Если HTTPS уже обслуживает Caddy на 443, подключите `web` к его Docker-сети
с alias `linklan-web` и добавьте в Caddy `reverse_proxy linklan-web:80` для
вашего домена. В клиенте достаточно `vpn.example.com`. Порт 8191 у самого
LinkLAN сохраняется. В этом случае `compose.tls.yml` не нужен; пример для
работающего стека — в инструкции обновления.

### Панель администратора

Панель использует отдельный токен. Для новой установки в каталоге проекта выполните

~~~bash
python3 scripts/init-admin-token.py
docker compose -f compose.yml -f compose.admin.yml up -d --build
~~~

Если используются дополнительные файлы Compose, укажите их перед
`-f compose.admin.yml`. Сохраняйте этот порядок при каждом пересоздании API.
Откройте `https://ваш-домен:8191/api/admin` или локально
`http://localhost:8191/api/admin` и введите содержимое `.secrets/admin-token`.
Скрипт сохраняет существующий токен. Храните его на сервере и передавайте только
через HTTPS вне localhost. Пароль аккаунта и флаг `--make-admin` доступа к панели
не предоставляют. [Настройка и ротация токена](docs/UPGRADE-0.5.0.md).

Для сервера с панелью администратора мониторинг включается командой

~~~bash
docker compose -f compose.yml -f compose.admin.yml --profile monitoring up -d
~~~

Prometheus: 127.0.0.1:9090; Grafana: 127.0.0.1:3000, пользователь admin, пароль
GRAFANA_PASSWORD из .env. Для удалённого просмотра используйте SSH forwarding.
У Grafana в MVP используется latest; перед production закрепите протестированный
образ по digest. Метрики остальных сервисов не опубликованы наружу.

## Windows-клиент

Распакуйте ZIP целиком со всеми DLL (.NET включён), запустите LinkLAN.exe и разрешите UAC. Wintun DLL должна
лежать рядом с EXE. В разделе «Настройки → Сервер» введите домен, например
`linklan.lknet.ru`, и нажмите «Сохранить». HTTPS и порт 443 выбираются
автоматически; для другого порта укажите `vpn.example.com:8191`.
Имя компьютера берётся из Windows и меняется в меню «Система».

На первом компьютере нажмите «Создать сеть», задайте имя и пароль.
На остальных — «Присоединиться», введите то же имя и пароль либо код
приглашения. После создания или вступления VPN подключается автоматически.
Если требуется одобрение владельца, введите имя сети и оставьте пароль пустым.
До одобрения рядом с сетью видна пометка «Ожидает принятия». После одобрения
выберите сеть и нажмите кнопку питания.
Кнопка ON/OFF включает и выключает выбранную сеть; контекстное меню сети
переключает подключение. В настройках доступны тёмная/светлая тема и
автоматическое подключение последней сети при запуске.

В разделе устройств доступны копирование IP, Ping, сведения о соединении,
удаление, блокировка и подтверждение заявки (последние действия — владельцу).
Игра подключается по IP участника. Broadcast discovery ещё не поддерживается.
Одновременно активна одна выбранная сеть. DNS и маршрут по умолчанию не меняются.

Профили разных серверов сохраняются отдельно в
%APPDATA%/LinkLAN/profile.dpapi. Существующий профиль 0.1.0 для того же сервера
переносится автоматически с сохранением устройства, сетей и прав владельца.
Не удаляйте этот файл при обновлении. Ed25519 private key и refresh token
защищены DPAPI текущего пользователя. Публичные ключи других устройств закрепляются
при первом соединении и не заменяются автоматически. Лог: %APPDATA%/LinkLAN/client.log;
включён вывод аварий Go runtime без логирования IP payload и секретных ключей.

HTTP разрешён только для localhost. Для изолированного теста LAN:
LinkLAN.exe --allow-http. Флаг не сохраняется между запусками.
После первого подключения к серверу доступен headless режим:

~~~powershell
.\LinkLAN.exe --headless --network NETWORK_UUID
~~~

Headless — запуск процесса, не Windows Service. GUI выполняет переподключение с
новой ephemeral key; при отзыве прав оно прекращается. После согласия в GUI
клиент разрешает входящий/исходящий трафик LinkLAN-engine.exe и все протоколы на своём
виртуальном адаптере, ограничивая их IP-адресом и подсетью выбранной сети.
Правила адаптера удаляются при отключении; согласие используется и в headless.
Без согласия клиент продолжает запуск, но новые разрешающие правила не создаёт.
Разрешить доступ можно через «Система → Исключения брандмауэра…».

## Сборка клиента в Docker

~~~bash
docker build -f Dockerfile.client --target artifacts \
  --output type=local,dest=./releases .
python3 scripts/publish-downloads.py
python3 scripts/package-update.py
~~~

Выход: полный WPF + Go пакет, versioned ZIP и NSIS Setup EXE, latest.json и SHA256.
Официальный Wintun 0.14.1 скачивается с wintun.net; ZIP проверяется по опубликованной
SHA-256, лицензия переносится в дистрибутив. Исходники драйвера не модифицируются.

Для новой версии обновляйте release-version,
ссылки/тексты лендинга. В предоставленном ZIP EXE не имеет Authenticode-подписи
издателя. Сборка установщика описана в Dockerfile.client и проверяется в CI.

## Обновления

WPF-клиент открывает GitHub Releases. Установите полный Setup либо замените
все файлы из ZIP: один EXE не содержит .NET runtime. `latest.json` и SHA256
публикуются для проверки целостности; автоматическая замена двух файлов из
старого Win32 updater для новой оболочки не используется. Тестовые пакеты
не имеют Authenticode-подписи. DPAPI-профиль при установке и удалении сохраняется.

## Архитектура и ограничения

API реплики используют общие PostgreSQL/Redis, Redis pub/sub и атомарные
операции PostgreSQL. Миграция сериализуется advisory lock. Масштабировать API:
docker compose up -d --scale api=3. DNS-based upstream Nginx и Prometheus находят
реплики. Нагрузочная проверка этого сценария пока не выполнена.

Relay — один узел MVP. Его UDP endpoint закреплён за процессом, поэтому обычный
round-robin load balancer для relay не подходит. Несколько регионов, выбор
RelayNode, QUIC/TCP fallback, мульти-активные сети и отдельная Windows-служба —
дальнейшие задачи. Требования 100 Mbps, 1 000/20 000 устройств и сроков подключения
не заявляются как достигнутые: нужны измерения.

SMTP восстановления требует STARTTLS (обычно host:587) и SMTP_FROM. Без SMTP
endpoint сообщает, что восстановление не настроено. Коды не возвращаются API
и не записываются в лог.

## Проверки

~~~bash
CGO_ENABLED=0 go test -mod=vendor -buildvcs=false ./...
go vet -mod=vendor -buildvcs=false ./...
docker compose -f compose.test.yml up --abort-on-container-exit --exit-code-from tests
docker compose -f compose.test.yml down -v
~~~

Криптография, replay window, сохранение nonce при online/offline, STUN, подпись
peer metadata, TLS validation, relay MAC/cookie и запрет межсетевого forwarding
проверены автоматическими тестами. Клиент cross-compiled Windows x64; server/relay
собраны Linux. Схема и полные SQL statements прошли синтаксический PostgreSQL parser.
Интеграционные PostgreSQL тесты включены, но без LINKLAN_TEST_DATABASE пропускаются.
Проверки Wintun и системных функций требуют Windows.
После исправления сборки проверка Go выполняется с пустым module cache и
`GOPROXY=off`: Linux server/relay, Windows x64 клиент и unit tests используют
только `vendor`. Если у вас падает старый `RUN go mod download`, примените
инструкцию из [docs/BUILD-TROUBLESHOOTING.md](docs/BUILD-TROUBLESHOOTING.md).

В integration tests создаётся отдельная случайная schema. Используйте только
выделенную тестовую БД, например Compose test-db; production database для тестов
не нужна. В compose.test.yml БД временная, без host ports.

## Структура

- cmd/server, internal/backend — REST, auth, сети, устройства, WebSocket, admin.
- cmd/relay, internal/relay — UDP auth, E2E ciphertext relay, bandwidth counters.
- internal/protocol, internal/stun — frame codec, X25519/HKDF/AES-GCM, RFC 5389 subset.
- desktop/LinkLAN.Desktop — Windows-интерфейс C# / WPF.
- cmd/client, internal/uibridge, internal/desktop, internal/tunnel — Go-движок, обмен с WPF, Wintun, DPAPI и маршруты.
- internal/updates, cmd/release — signed package verification и release ZIP.
- web — самостоятельный статический лендинг, включая downloads после публикации.
- deploy — Nginx/TLS, Prometheus/Grafana.
- docs — архитектура, API, ограничения и проверка на Windows.

У внешне опубликованного лендинга есть только статические страницы и скачивание;
VPN API и UDP-сервисы необходимо развернуть на вашем Docker-host.

Референсы: https://go.dev/ref/mod#vendoring ; https://www.wintun.net/ ;
https://git.zx2c4.com/wintun/about/ ;
https://go.dev/doc/install/source ;
https://pkg.go.dev/golang.org/x/crypto/argon2 ;
https://www.rfc-editor.org/rfc/rfc5389 .
