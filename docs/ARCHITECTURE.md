# Компоненты и протокол LinkLAN/1

API и WebSocket передают только account/network/peer metadata. Backend не имеет
private Ed25519/X25519 keys и traffic session keys. Redis содержит presence,
relay authorization keys, challenge и pub/sub; PostgreSQL — долговременные данные.

1. Клиент создаёт Ed25519 identity; private key сохраняет только под DPAPI.
2. Backend проверяет proof-of-possession при регистрации устройства.
3. На каждый Connect генерируется новая ephemeral X25519 private key.
4. One-use backend challenge связывает Ed25519 signature с device ID, network ID,
   ephemeral public key и local endpoint.
5. Peers проверяют signature и pinned identity, затем выполняют X25519/HKDF.
6. AES-256-GCM keys раздельны по направлениям и сети; transcript включает обе
   ephemeral public keys, оба peer ID и network ID.
7. UDP socket используется одновременно для STUN, P2P и relay registration.
8. Relay выдаёт endpoint-bound HMAC cookie. Клиент доказывает владение отдельным
   authorization key, выданным по TLS. Сам key не передаётся UDP registration.
9. Direct probes/ack шифруются. Relay ack не переводит маршрут в P2P.
10. Direct route живёт 6 s после authenticated packet; новые probes идут каждые
    2 s. При отсутствии direct используется relay. Inner TCP выполняет свой retry.

## Frame

| Байты | Поле |
|---|---|
| 0–3 | LLP1 |
| 4 | protocol version 1 |
| 5 | Data / Probe / ProbeAck |
| 6–7 | ciphertext length, big endian |
| 8–23 | network UUID |
| 24–39 | source device UUID |
| 40–55 | destination device UUID |
| 56–63 | 64-bit sequence, big endian |
| 64–71 | transcript session ID |
| 72… | AES-GCM ciphertext + 16-byte tag |

Полный header — AAD. Nonce: четыре нуля + 64-bit sequence. При 2^32 sent packets
нужна новая session; GUI также переподключается через 6 часов. Receive window
допускает reordering на 1024 пакета и обновляется только после успешной AEAD.
Channel state сохраняется при исчезновении peer из presence и при повторном
появлении того же ephemeral key: counters/windows не сбрасываются. Это покрыто
отдельным regression test.

Relay envelope: LLR1 (4), sender UUID (16), sequence (8), HMAC-SHA256 (32),
готовый LLP1 frame. Relay проверяет HMAC/replay, source address, authorization
generation и совпадение network ID отправителя/получателя. Payload не расшифровывает.

## Трафик и маршруты

Адаптер Wintun принимает IPv4 с назначенного устройству адреса. Для входящих
пакетов проверяются адрес отправителя и адрес назначения. Помимо своего IP
допустимы только ограниченные UDP-объявления внутри активной сети. Это
255.255.255.255, широковещательный адрес назначенной /24 и 224.0.2.60:4445.
Оба порта должны быть не ниже 1024. Фрагменты и IP-опции исключены из
групповой доставки. Каждый участник получает отдельную зашифрованную копию.
Отправитель ограничен 8 объявлениями и 256 копиями в секунду, получатель
принимает до 8 объявлений в секунду от одного источника и 256 суммарно.

MTU адаптера составляет 1280. Система выполняет сегментацию TCP и фрагментацию
IPv4. Windows добавляет маршрут /24 при назначении IP. Маршрут по умолчанию
и DNS сохраняются. При конфликте с локальным маршрутом подключение прерывается.

## Резервный канал

Если регистрация UDP на ретрансляторе не подтверждена за 8 секунд или
подтверждений нет 25 секунд, клиент пробует WebSocket через API. Запрос
привязан к устройству, пользователю, сеансу входа и поколению VPN. В Redis
на одно поколение выдаётся одна аренда с обновлением каждые 10 секунд.
Через подключённый UDP-сокет API пересылает только сообщения LinkLAN на
заданный администратором relay. Внутренний префикс LLT1 при регистрации
скрывает адрес сокета API от других клиентов. Проверки cookie, MAC, доступа
к сети и повторов продолжают действовать. Прямой P2P UDP сохраняет приоритет.

Пользовательский прокси работает с HTTPS и WebSocket через HTTP CONNECT.
В поставляемой копии gorilla/websocket исправлена обработка отказа CONNECT
без текстовой причины. При обновлении vendor проверяйте этот случай тестом
TestProxyConnectWithoutReason.

## Масштабирование

API stateless относительно live WebSocket deliveries; общий Redis pub/sub,
PostgreSQL row locks и refresh family locks. Добавление replicas не требует
sticky HTTP sessions. WebSocket остаётся на выбранной replica до reconnect.
База требует backup; Redis не заменяет PostgreSQL.

Relay имеет process-local UDP bindings. Масштабировать его простым --scale
без распределения конкретных relay endpoints нельзя. Следующая итерация —
RelayNode records, region selection, auth tickets per node, fleet telemetry,
multiple public UDP endpoints и проверенные capacity limits.

Между API и ретранслятором по-прежнему нужен UDP. P2P TCP, QUIC, TURN/TCP, Ethernet L2 и
прозрачное объединение physical subnets в этой версии отсутствуют.

