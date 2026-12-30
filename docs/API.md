# REST / WebSocket API

Корень через Nginx: https://host:8191/api; через внешний Caddy: https://host/api.
Для защищённых методов:
Authorization: Bearer ACCESS_TOKEN. JSON bodies не больше 16 KiB.
Длительные access tokens в URL не используются. JWT TTL 15 min, refresh family
TTL 30 days. Вращение refresh одноразовое; replay отзывает всю family.

| Метод | Путь | Основные поля JSON |
|---|---|---|
| POST | /auth/device/challenge | public_key |
| POST | /auth/device | name, public_key, challenge, signature, version |
| POST | /auth/register | email, name, password |
| POST | /auth/login | email, password |
| POST | /auth/refresh | refresh_token |
| POST | /auth/logout | {} |
| POST | /auth/forgot | email |
| POST | /auth/reset | token, password |
| GET | /me | — |
| GET | /networks?device_id=UUID | — |
| GET | /networks/state?device_id=UUID | —; список {network, peers} |
| POST | /networks | name, description, mode, password, max_members, device_id |
| GET / DELETE | /networks/{id} | — |
| POST | /networks/{id-or-name}/join | device_id, password, token |
| POST | /networks/{id}/leave | device_id |
| GET | /networks/{id}/members | — |
| DELETE | /networks/{id}/members/{peer} | — |
| POST | /networks/{id}/members/{peer}/approve | {} |
| POST | /networks/{id}/members/{peer}/block | {} |
| POST | /invite | network_id, uses, hours |
| GET | /invite/{token} | — |
| POST | /devices/register | name, public_key, signature, version |
| GET | /devices | — |
| POST | /devices/{id}/challenge | {} |
| POST | /devices/{id}/session | network_id, challenge, signature, ephemeral_key, local_endpoint |
| POST | /devices/{id}/heartbeat | generation |
| DELETE | /devices/{id}/session | generation |
| GET | /ws | WebSocket Upgrade + Authorization header |

Панель доступна по `/api/admin`. Через Nginx с лендингом также работает `/admin`.
Для команд администрирования нужен заголовок `Authorization: Bearer ADMIN_TOKEN`.
Токен задаётся через `ADMIN_TOKEN_FILE` или `ADMIN_TOKEN`. Без настройки токена
сервер отклоняет запросы панели. JWT пользователя, включая администратора, для них не подходит.

| Метод | Путь относительно /api | Назначение |
|---|---|---|
| GET | /admin/state | Состояние сервера и данные текущей страницы |
| GET | /admin/logs | События текущего экземпляра API и доступные метрики relay |
| GET | /admin/members?network=UUID | Участники сети |
| POST | /admin/block | kind, id, blocked |
| POST | /admin/manage | kind, id, action и параметры операции |
| POST | /admin/member | network, device, action (approve, block, remove) |
| POST | /admin/create | kind, data |
| POST | /admin/settings | registration_open, maintenance |

`GET /admin/logs` доступен с токеном администратора в заголовке
`Authorization: Bearer …`. Публичный путь через шлюз — `/api/admin/logs`.
Ответ JSON с `Cache-Control: no-store` содержит `generated_at`, `version`,
`capacity` и массив `events` от новых записей к старым. В каждой записи
есть время `time`, код HTTP `status`, операция `action` и тип события `event`.
Путь в операции использует шаблон маршрута без параметров запроса.
До выбора маршрута операция может иметь значение `API`. В памяти одного
процесса хранится до 300 событий. При перезапуске процесса история очищается.
Если доступны метрики ретранслятора, объект `relay` содержит `online`, `bytes`,
`packets`, `dropped` и `updated_at`. Все даты отчёта приведены в UTC.

Начиная с 0.8.3 временные сбои PostgreSQL или Redis при проверке
доступа к VPN возвращают HTTP 503. Продление сеанса можно повторить.
См. [диагностику переподключений](UPGRADE-0.8.3.md#диагностика).

Health /api/health; /api/metrics закрыт на публичном Nginx и доступен Prometheus
на private Docker network.

Public key / signature encoded RawStd base64. Relay key encoded RawURL base64.
В 0.2.0 клиент использует автоматический доступ по ключу устройства:
`/auth/device/challenge` выдаёт challenge на 30 секунд, связанный с public_key.
Сообщение Ed25519 для `/auth/device`:

~~~text
LinkLAN device access|CHALLENGE|PUBLIC_KEY|NAME|VERSION
~~~

Challenge принимается один раз. Ответ содержит обычные access_token,
refresh_token, user и объект device. Один ключ всегда возвращает тот же
device/user, включая устройства старых email-аккаунтов. Заблокированный
ключ не получает новую личность. Новые устройства получают внутреннего
пользователя device_only без возможности парольного входа. Email-методы
сохранены для совместимости.
`/networks/state` проверяет принадлежность device_id текущему пользователю;
возвращает сети устройства и допустимый список участников для каждой.
При `status=pending` устройство ждёт решения владельца. Подключение возможно
только при `status=approved` и `blocked=false`. Для заблокированного участника
`/networks/{id}/leave` возвращает 403 и сохраняет блокировку. Изменение доступа
к одной сети сохраняет текущий VPN-сеанс устройства в другой сети.

Ed25519 registration message:
LinkLAN registration|NAME|PUBLIC_KEY

Session message:
LinkLAN session|CHALLENGE|DEVICE_UUID|NETWORK_UUID|EPHEMERAL_KEY|LOCAL_ENDPOINT

Создание сети или приглашения возвращает 201, отправка заявки на вступление — 202.
Ошибка JSON: {"error":"описание"}. 401 — нет сессии/отзыв; 403 — нет прав;
409 — конфликт/заменённый tunnel session; 429 — rate limit.

WebSocket messages: {"type":"peer_online","network_id":"UUID"} и другие:
ready, peer_offline, peer_joined, peer_removed, network_updated, endpoint_updated.
События — сигнал повторно прочитать актуальный REST snapshot, не полная копия
состояния. Периодический REST sync нужен и при работающем WebSocket.

## Каталог и управление сетью в 0.8.0

Все маршруты ниже используют заголовок `Authorization: Bearer …` и обычный
префикс `/api`. При подключении непосредственно к сервису API префикс опускается.

| Метод и путь | Параметры и результат |
|---|---|
| `GET /game-networks?q=arena` | До 50 опубликованных сетей этого сервера. Необязательный поиск по части названия, до 100 байт. Поля каждой записи — `id`, `name`, `mode`, `members`, `max_members`. |
| `POST /game-networks` | JSON с `name`, `device_id`, `mode="approval"`, `game_listed=true` и необязательным `max_members`. Создаёт опубликованную сеть, отвечает 201. |
| `POST /game-networks/{id}/join` | JSON с `device_id`. Повторно проверяет публикацию и принимает заявку. Для ожидающего устройства возвращает 202 и статус `pending`. |
| `POST /networks/{id}/listing` | Владелец передаёт `game_listed` типа boolean. Доступно только для режима `approval`. |
| `POST /networks/{id}/rename` | Владелец передаёт `name`, 1–100 байт. |
| `POST /networks/{id}/password` | Владелец передаёт `password`, 12–256 байт. Сеть должна быть в режиме `password`. |

Публичность по умолчанию отключена. Пока сеть опубликована, коды
приглашений недоступны для выдачи и не дают вступать без одобрения.
Устройство может состоять не более чем в 128 сетях с учётом заявок.
Отказ с кодом 409 при превышении лимита сохраняет прежний список.
Переименование и смена пароля не отзывают доступ существующих участников.

### Резервный транспорт

`GET /devices/{id}/relay` с WebSocket Upgrade кроме Bearer требует заголовок
`X-LinkLAN-Generation` с текущим поколением VPN. Каждое бинарное сообщение
содержит одну целую датаграмму. Клиент отправляет LLH1, LLA1 и LLR1, а
получает LLC1, LLO1 и LLP1. Для событий управления остаётся отдельный `/ws`.
