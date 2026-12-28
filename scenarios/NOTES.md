# Заметки по сценариям: lock-contention, max-connections-exhausted, orphaned-replication-slot

Файл не загружается как сценарий: `scenario.LoadDir` берёт только `*.yaml`/`*.yml`.

## 1. lock-contention: почему долгая транзакция запускается через shell

### Проблема с `Step.Type=sql`

`RunStep` для `type: sql` вызывает `docker.Client.QueryValue`, а тот делает
один `pools.Query(ctx, query)` и сразу закрывает rows. Соединение возвращается
в пул, а транзакция, начатая этим же запросом, завершается вместе с ним:
`BEGIN; UPDATE ...;` без `COMMIT` откатится, row lock снимется.

Запрос `BEGIN; UPDATE ...; SELECT pg_sleep(600);` формально удержит транзакцию,
но:

* `RunStep` не имеет собственного таймаута: inject зависнет на 600 секунд
  (отменить можно только Ctrl+C);
* после возврата из `pg_sleep` соединение всё равно закроется и транзакция
  откатится, то есть к моменту старта detect блокировки уже не будет.

Новый `Step.Type` под это не добавлялся: по условию задачи его нельзя вводить
без согласования с архитектором.

### Текущее решение

Inject пишет скрипт в `/tmp` и запускает его через `setsid` с полным
редиректом:

```sh
su postgres -c 'cat > /tmp/walrus_lock_holder.sh' <<'SH'
#!/bin/sh
PGAPPNAME=walrus_lock_demo_holder \
  setsid psql -U postgres -d postgres \
  -c "BEGIN; UPDATE walrus_lock_demo SET value = value + 1 WHERE id = 1; SELECT pg_sleep(600);" \
  >/dev/null 2>&1
SH
su postgres -c 'setsid sh /tmp/walrus_lock_holder.sh >/tmp/walrus_lock_holder.log 2>&1 &'
```

`setsid` даёт отдельную группу процессов, полный редирект не даёт фоновому
psql удерживать поток `docker exec`, а запуск из файла избавляет от
экранирования. `psql` живёт после выхода `sh`, соединение не закрывается,
транзакция остаётся открытой. Вторая фоновая сессия пытается обновить ту же
строку и встаёт в ожидание. `sleep 1` в конце шага гарантирует, что держатель
успел взять блокировку до старта ожидающего.

Это не меняет `internal/scenario` и `internal/engine`.

### Открытый вопрос архитектору

Нужен ли в DSL первоклассный примитив для долгоживущей сессии? Варианты:

1. `Step.Type=session` / `Step.Type=script` с явным жизненным циклом
   (`start`/`stop`) и хранением handle между inject и resolve.
2. Разрешить `type: sql` с флагом «не закрывать соединение», но тогда движку
   нужен менеджер сессий и таймаут на шаг.
3. Оставить shell-обход как официальный приём и описать его в
   `scenarios/README.md`.

Пока выбран вариант 3: он работает на текущем движке и не расширяет контракт
`Executor` вслепую. Минус - зависимость от `psql` и фоновых процессов внутри
контейнера; при будущем отказе от psql в пользу только pgx приём придётся
пересмотреть.

### Почему detect ищет `granted=false` через relation-lock сессии

На живом стенде ожидание row lock выглядит так:

* у держателя - `locktype=transactionid`, `granted=true`;
* у ожидающего - `locktype=transactionid`, `granted=false`, `relation=NULL`;
* при этом ожидающий уже держит `relation`-локи (`RowExclusiveLock`) на
  `walrus_lock_demo`.

Поэтому нельзя просто фильтровать `pg_locks.relation = 'walrus_lock_demo'::regclass`
и `granted=false`: у ожидающего relation-локи как раз `granted=true`.
Детектор считает невыданные локи сессий, у которых есть выданный relation-lock
на демо-таблицу. Это проверено: возвращает `1` при инъекции и `0` после
удаления держателя.

## 2. max-connections-exhausted: что выяснилось на живом стенде

### `ALTER SYSTEM` не работает: Patroni перекрывает параметр

`patronictl.yml` содержит `bootstrap.dcs.parameters.max_connections: 100`.
Bootstrap переносит это в DCS, и Patroni запускает PostgreSQL с аргументом
`--max_connections=100`. В `pg_settings`:

```
setting = 100, source = command line, pending_restart = f
```

`ALTER SYSTEM SET max_connections = 5` пишет `postgresql.auto.conf`, но
командная строка имеет приоритет, поэтому действующее значение не меняется
и `pending_restart` остаётся `false`.

Рабочий путь - изменить параметр в DCS:

```sh
patronictl edit-config walrus -p max_connections=25 --force
```

`patronictl` доступен по имени; конфиг подхватывается из
`PATRONICTL_CONFIG_FILE=/etc/patroni/patroni.yml`, поэтому `-c` не нужен.

После этого Patroni на очередном цикле (`loop_wait=10s`) видит расхождение и
выставляет `pending_restart=true`. Только тогда `patronictl restart` применит
новое значение. Если перезапустить сразу после `edit-config`, Patroni ещё
держит старую конфигурацию - это проверено, значение остаётся 100.

### Почему 25, а не 5

Patroni валидирует параметры из DCS: `max_connections` имеет
`IntValidator(min=25)`. Значение 5 отклоняется с записью в лог:

```
WARNING postgresql parameter max_connections=5 failed validation, defaulting to 100
```

Поэтому сценарий использует минимально допустимое 25. Первый шаг
`ALTER SYSTEM SET max_connections = 25` оставлен намеренно: это ловушка,
которую учащийся видит в inject, а hints объясняют, почему она не сработала.

### Detect: реальное исчерпание, а не смена конфига

Вариант «проверить `current_setting('max_connections') = 25`» срабатывал бы
сразу после рестарта, ещё до нагрузки, и не демонстрировал бы симптом.
Выбран вариант с реальным исчерпанием:

* `superuser_reserved_connections=3`, поэтому обычным ролям доступно
  `max_connections - 3 = 22` слота;
* в эти 22 слота входят и walsender'ы двух реплик, поэтому `walrus_admin`
  получает 20 соединений, а остальные попытки падают с
  `FATAL: remaining connection slots are reserved for roles with the SUPERUSER attribute`;
* детектор считает занятые слоты не-superuser ролями (`client backend` +
  `walsender`) и сравнивает с той же формулой.

Проверено: при 25/3 и 30 попытках нагрузка даёт ровно 22 занятых обычных слота,
детектор возвращает `true`, а новая `walrus_admin`-сессия получает FATAL.
`postgres` при этом подключается через зарезервированные слоты - поэтому CLI
и Patroni сохраняют доступ к primary.

Один залповый старт 30 psql ненадёжен: во время шторма транзитные соединения
занимают слоты, часть попыток получает FATAL, а после их выхода один слот
остаётся свободным (наблюдалось 19 `walrus_admin` + 2 walsender = 21 из 22).
Поэтому inject делает две волны с паузой 3 секунды: вторая заполняет остаток.
Альтернатива - считать свободные слоты и добивать по одному, но тогда
счётный psql сам занимает superuser-слот в момент подключения новой сессии.

### Рестарт и транспортные ошибки

`patronictl restart` рвёт все соединения к primary на несколько секунд.
Это безопасно для detect: `engine.checkOnce` логирует ошибки `Resolve`/`Check`
и продолжает поллинг, не считая их фатальными. `poll_interval: 3s` уменьшает
число транзитных ошибок, но корректность обеспечивает именно логика движка.
Inject завершает рестарт до старта detect, поэтому основной риск - не рестарт,
а гонка с переподключением walsender'ов; перед нагрузкой стоит `sleep 3`.

Отдельная гонка обнаружена в inject: движок резолвит `target: primary` ПЕРЕД
каждым шагом. Если сделать рестарт отдельным шагом, следующий шаг резолвит
primary в момент, когда PostgreSQL ещё поднимается: `pg_is_in_recovery()` не
отвечает, и движок падает с `primary not found`. Поэтому рестарт, ожидание
готовности и нагрузка объединены в один shell-шаг: target резолвится до
рестарта, а внутри шага мы ждём `pg_is_in_recovery() = false`.

### Resolve

Порядок важен: сначала завершаются фоновые `walrus_conn_flood`, затем
`ALTER SYSTEM RESET`, затем DCS возвращается к 100 и делается рестарт.
Без снятия нагрузки новая psql-сессия для проверки `pending_restart` не смогла
бы подключиться: все три superuser-слота заняты Patroni и пулом движка.

## 3. orphaned-replication-slot: почему детектор про конкретный слот

На стенде `use_slots: true`, поэтому Patroni держит физические слоты `pg1` и
`pg3`. При кратком отключении реплики её слот становится `active=false` -
детектор `WHERE active = false` дал бы ложное срабатывание. Сценарий создаёт
и проверяет собственный слот `orphaned_slot_demo`, а не любой неактивный.

Создание и удаление идемпотентны через `WHERE NOT EXISTS` / `WHERE EXISTS`:
повторный запуск после прерванной сессии не падает на «already exists» или
«does not exist». `RunStep` для `type=sql` игнорирует `ErrNoRows`, поэтому
пустой результат идемпотентного запроса - не ошибка.

Слот удерживает WAL от переработки, но общий размер `pg_wal` на простаивающем
стенде может не измениться: новых сегментов нет, а уже существующие остаются.
Удержание надёжнее наблюдать по `restart_lsn` и
`pg_wal_lsn_diff(pg_current_wal_lsn(), restart_lsn)`; для роста каталога нужна
WAL-нагрузка. На детектор это не влияет - он проверяет `active = false`.

## 4. PgBouncer: роль в едином образе и auth_query

PgBouncer добавлен как дополнительный компонент стенда, а не замена прямых
подключений: `walrus-pg1..3` на портах 5432/5433/5434 работают как раньше.
Пул слушает `localhost:6432`.

### Почему роль образа, а не отдельный compose-сервис

Выбран вариант «ещё одна роль единого образа» (`command: ["pgbouncer"]`,
диспетчеризация в `provisioning/docker/entrypoint.sh`). Причины:

- это уже принятый паттерн `dcs | patroni | haproxy`: один образ, один набор
  утилит (`psql`, `pgrep`, `jq`) и одна сборка Ansible;
- отдельный образ потребовал бы второй Dockerfile/сборки и дублирования
  провижининга, не давая ничего взамен: версия pgbouncer та же, зависимости
  те же;
- конфигурация всё равно рендерится при старте контейнера, как у Patroni и
  HAProxy, поэтому «отдельный сервис» не упростил бы шаблоны.

Отдельный compose-сервис — только оркестрация (имя контейнера, порт,
healthcheck), сам процесс всё равно запускается ролью образа из
`entrypoint-pgbouncer.sh`.

### auth_query: почему HAProxy:5000 и отдельная роль

`[databases] postgres` и `auth_query` смотрят на `walrus-haproxy:5000`, а не
на конкретный `walrus-pgN`. HAProxy уже отслеживает текущего primary по REST
API Patroni. Если смотреть на узел напрямую, pgbouncer пришлось бы учить
топологии (или перезапускать при failover). Одна и та же точка для трафика и
для auth_query исключает расхождение «пул думает одно, auth_query другое».

Статического `userlist.txt` с паролями прикладных ролей нет. В файле лежит
только служебная роль `walrus_pgbouncer_auth`: без её пароля pgbouncer не
сможет подключиться к Postgres, чтобы выполнить `auth_query`. Пароли
`postgres`, `walrus_admin` и любых будущих ролей отдаёт
`public.walrus_pgbouncer_auth(text)` — `SECURITY DEFINER`-функция из
`seed-data.sh.j2`, возвращающая SCRAM-verifier из `pg_authid`. Функция
принадлежит superuser, `search_path` зафиксирован, `EXECUTE` снят с `PUBLIC`
и выдан только auth-роли. Новая роль в Postgres становится доступна через пул
без правки `userlist.txt` и без перезапуска pgbouncer.

`auth_type = scram-sha-256` соответствует `password_encryption` кластера.
PgBouncer 1.18 (Debian bookworm) поддерживает SCRAM pass-through: verifier
из `auth_query` используется и для проверки клиента, и для входа в backend,
поэтому пароли в открытом виде нигде не хранятся.

### Режим пула и совместимость

`pool_mode = transaction`: серверное соединение возвращается в пул после
`COMMIT`. Каждый шаг CLI (`type: sql`) — отдельный короткий запрос, session
pooling не нужен. Сценарии, которые полагаются на состояние сессии между
запросами, должны явно использовать прямые цели `primary`/`replica` или имя
контейнера.

`target: pgbouncer` резолвится в `walrus-pgbouncer`, SQL идёт на
`localhost:6432`, shell — внутрь контейнера. Псевдо-узел не входит в карту
`DefaultNodes`, поэтому перебор `primary`/`replica` не видит пул и не может
принять его за primary. Явные имена контейнеров и роли не изменились.
Будущие сценарии вокруг пула помечаются `category: connection-pooling`.

## 5. Пять сценариев `connection-pooling` (id 66–70)

Сценарии вокруг пула не трогают сам PostgreSQL-кластер: `inject` правит
`/etc/pgbouncer/pgbouncer.ini`, делает `chown`/`chmod` и `RELOAD`, а `resolve`
возвращает исходные значения. Прямые подключения к `walrus-pg1..3`
продолжают работать, поэтому инцидент виден только через `localhost:6432`.

| id | title | причина сбоя |
|---|---|---|
| 66 | `pgbouncer-pool-exhausted` | `default_pool_size=2`, `reserve_pool_size=0`, 4 долгих клиента |
| 67 | `pgbouncer-max-client-conn-reached` | `max_client_conn=5`, все слоты занимаются по одному |
| 68 | `pgbouncer-session-state-lost` | `SET` без `LOCAL` в transaction pooling + конкурирующий клиент |
| 69 | `pgbouncer-login-fails-config-error` | `auth_query` на несуществующую функцию |
| 70 | `temp-table-lost-after-idle-pause` | `server_idle_timeout=2` и `TEMP TABLE` между транзакциями |

> **id 67: заполнять слоты по одному.** Если запустить всех клиентов залпом,
> PgBouncer успевает отклонить часть подключений, пока остальные ещё
> логинятся, и один слот остаётся свободным. Тогда detect подключается в него
> и ложно сообщает, что симптома нет. Inject занимает слоты последовательно,
> проверяя пробой (`SELECT 1`), пока не получит `no more connections allowed`.
> После `RELOAD` нужна пауза ~2s: само admin-подключение ещё держит слот.

### Почему понадобился `Detect.Type: shell`

`SHOW POOLS/CLIENTS/CONFIG` выполняются только в admin console
(`psql -d pgbouncer`). Обычный `type: sql` через `target: pgbouncer` идёт в
базу `postgres`, где `SHOW` не работает. Поэтому в `Detect` добавлено поле
`cmd` и `type: shell`: команда исполняется через `sh -c` внутри контейнера,
сравнивается `TrimSpace(stdout)`, а ненулевой код возврата считается ошибкой
детектора. Это то же поведение, что у `type: shell` в inject/resolve, без
нового target и без изменений в topology.

### Почему id 3 не тронут

`max-connections-exhausted` остаётся на прямых портах `primary` и проверяет
лимиты PostgreSQL. Id 67 проверяет другой слой — клиентские сокеты
PgBouncer. Симптомы различаются: `remaining connection slots are reserved`
против `no more connections allowed (max_client_conn)`.

### Ограничение формулировки id 70

`server_idle_timeout` в transaction pooling не даёт клиенту TCP reset:
pgbouncer прозрачно выдаёт новое серверное соединение. Наблюдаемый симптом —
потеря session-scoped состояния (`TEMP TABLE`, `PREPARE`, `SET`). Если нужен
именно разрыв клиентского соединения по простою, это `client_idle_timeout`;
смешивать эти причины в одном сценарии не стоит.

## 6. Атомарный `StartSession`: частичный UNIQUE-индекс

Проверка `GetActiveSession` в CLI и последующий `StartSession` внутри
`engine.Run` не были атомарны: два процесса `walrus run` могли оба увидеть
"активной сессии нет" и создать по строке `in_progress`. Инвариант "не более
одной активной сессии" теперь закреплён в схеме:

```sql
CREATE UNIQUE INDEX sessions_single_active_idx
    ON sessions (status)
    WHERE status = 'in_progress' AND finished_at IS NULL;
```

`StartSession` выполняет `INSERT ... ON CONFLICT DO NOTHING`; если строка не
вставилась (`RowsAffected() == 0`), возвращается `ErrSessionAlreadyActive`.
Данные существующей сессии вызывающий получает через `GetActiveSession`, так
что сигнатура `StartSession(scenarioID) (int64, error)` не изменилась.

### Почему не `BEGIN IMMEDIATE`

`database/sql` не умеет открывать транзакцию в режиме `IMMEDIATE`
(`BeginTx` всегда `DEFERRED`). Варианты обойти это хуже для текущего кода:

- DSN-параметр `_txlock=immediate` у `modernc.org/sqlite` меняет режим ВСЕХ
  транзакций соединения и требует переписывать формирование DSN;
- ручной `BEGIN IMMEDIATE` через `db.Conn` обходит бухгалтерию `database/sql`
  (нужны свои `ROLLBACK`, обработка паник и retry на `SQLITE_BUSY`).

Частичный индекс декларативен: он защищает инвариант на уровне файла БД, в том
числе от двух процессов и от прямых SQL-записей, не требует retry-цикла и
работает с уже выставленным `PRAGMA busy_timeout = 5000`. `ON CONFLICT DO
NOTHING` избавляет от разбора кодов `SQLITE_CONSTRAINT` конкретного драйвера.

### Миграция старых БД

До этого изменения уникального индекса не было, поэтому в существующем
`state.db` могли остаться две активные строки. Перед созданием индекса
`migrate` оставляет активной только последнюю (`started_at DESC, id DESC`), а
остальные закрывает как `reset` с текущим `finished_at`: возобновить всё равно
можно лишь одну, а иначе `CREATE UNIQUE INDEX` упал бы на испорченной БД.

### CLI

Реактивный путь (`engine.Run` → `StartSession` вернул
`ErrSessionAlreadyActive`) и превентивная проверка `GetActiveSession` сведены
в один цикл в `runScenario`: пользователь видит тот же выбор
`continue`/`reset`/`giveup`, а не сырую ошибку SQLite.

## 7. patroni-recreates-replication-slot: постоянные слоты в DCS

Проверено на Patroni 3.3.2: слот, добавленный через
`patronictl edit-config walrus -s slots.extra_replication_slot.type=physical --force`,
создаётся на primary в течение цикла Patroni. После
`SELECT pg_drop_replication_slot('extra_replication_slot')` слот исчезает, но
Patroni возвращает его примерно через `loop_wait` (10 секунд), потому что
описание остаётся в DCS. Это и есть ловушка сценария.

Удаление через `patronictl edit-config walrus -s slots.extra_replication_slot=null --force`
убирает описание из DCS, после чего Patroni удаляет слот как неизвестный.
`patronictl reload walrus --role primary --force` применён в resolve сразу
после edit-config, чтобы не ждать очередного HA-цикла; на живом стенде
DCS-watch обычно будит Patroni и без reload, но reload входит в правильный
runbook и не вредит идемпотентному повтору.

Детектор намеренно состоит из двух условий (OR): слот есть в
`pg_replication_slots` **или** его имя всё ещё есть в `patronictl show-config`.
Без второго условия `pg_drop_replication_slot()` давал бы ложный `done` в
паузе до пересоздания слота. Проверка `patronictl show-config` идёт shell-шагом
на primary: `type: sql` не умеет читать DCS Patroni.

## 8. Параметрические OPS-сценарии (id 98–105)

Восемь сценариев вокруг параметров PostgreSQL. Параметры, которые Patroni
передаёт через command line (`max_wal_senders`, `max_prepared_transactions`,
`max_locks_per_transaction`), меняются только через DCS и `pending_restart`;
после отката DCS реплики могли успеть получить `pending_restart` со старым
значением, поэтому resolve перезапускает и реплики (`patronictl restart walrus
--role replica --force`), затем ждёт двух `streaming`-подключений. Параметры
из `postgresql.conf`/`postgresql.auto.conf` меняются через `ALTER SYSTEM` и
`pg_reload_conf()`, кроме `archive_mode`, которому нужен рестарт postmaster.
`ALTER SYSTEM` на каждом узле свой, поэтому resolve сбрасывает параметр явно на
`walrus-pg1`, `walrus-pg2` и `walrus-pg3`, а не только на текущем primary.

| id | title | параметр/приём | проверено на стенде |
|---|---|---|---|
| 98 | `report-sort-temporary-file-error` | `temp_file_limit='64kB'` | 8000 строк `repeat(md5,60)` при `work_mem=8MB` уходят во временные файлы и падают с `temporary file size exceeds temp_file_limit`; 4000 строк не падали. PL/pgSQL-функция ловит `configuration_limit_exceeded` и возвращает `true` |
| 99 | `idle-client-connection-terminated` | `ALTER ROLE ... SET idle_session_timeout='2s'` | `psql` под ролью после `sleep 4` получает `FATAL: terminating connection due to idle-session timeout`; после `ALTER ROLE ... RESET` новые сессии работают сразу, рестарт не нужен |
| 100 | `new-replica-basebackup-fails` | DCS `max_wal_senders=3` | Две реплики держат два walsender'а; `pg_basebackup -X stream` от `replicator` падает с `number of requested standby connections exceeds max_wal_senders (currently 3)`. Patroni принимает минимум 3 |
| 101 | `wal-archive-stays-empty` | `archive_mode=on`, `archive_command='/bin/true'` | Архиватор считает WAL успешным (`archived_count` растёт, `last_archived_wal` заполнен, `failed_count=0`), `.ready` исчезает, но файла в `/var/lib/postgresql/wal_archive` нет. `archive_mode` требует рестарта; при `/bin/false` росли бы `failed_count` и `.ready` оставался |
| 102 | `second-prepared-transaction-fails` | DCS `max_prepared_transactions=1` | Подготовленная `walrus_ptx_demo` занимает единственный слот; следующая `PREPARE TRANSACTION` падает с `maximum number of prepared transactions reached`. Завершать prepared нужно до рестарта с `max_prepared_transactions=0` |
| 103 | `two-transactions-stuck-in-lock-cycle` | `deadlock_timeout='10s'` | Две фоновые psql-сессии обновляют строки 1 и 2 в разном порядке с `pg_sleep(1)` и входят в настоящий deadlock. Детектор ищет взаимный цикл через `pg_blocking_pids` и `wait_event_type='Lock'` с длительностью больше 3s, иначе штатный `deadlock_timeout=1s` успевает разрешить цикл до срабатывания |
| 104 | `many-locks-out-of-shared-memory` | DCS `max_locks_per_transaction=32` | При 32 слотах транзакция с 8000 advisory xact-блокировками падает с `out of shared memory`; порог между 6500 (ok) и 7000 (fail), при штатных 64 функция проходит. Patroni принимает минимум 32 |
| 105 | `tenant-report-seqscan` | `random_page_cost=100` | На таблице 50000 строк с индексом по `tenant_id` план `tenant_id=42` становится `Seq Scan`; после сброса возвращается `Bitmap Heap Scan` + `Bitmap Index Scan` (не простой `Index Scan`). Детектор проверяет верхний `Node Type` через `EXPLAIN (FORMAT JSON)` |

Полезные наблюдения по инструментам:

- `python`/`jq` для JSON-плана не нужны: helper-функция PL/pgSQL выполняет
  `EXPLAIN (FORMAT JSON) ... INTO p` и возвращает `p->0->'Plan'->>'Node Type'`.
- Для `temp_file_limit` ошибка имеет SQLSTATE `configuration_limit_exceeded`,
  её удобно ловить в PL/pgSQL, не парся текст ошибки.
- `pg_basebackup` внутри контейнера лежит в
  `/usr/lib/postgresql/16/bin/pg_basebackup`; для `replicator` нужен
  `PGPASSWORD=walrus` и `-w -h 127.0.0.1`.
- `archive_mode=on` и `archive_command` сбрасываются в `resolve` на всех трёх
  узлах; после снятия `archive_mode` нужен рестарт primary, чтобы он стал
  `off`, а файлы `.ready` и каталог архива чистятся вручную.
- Для `pg_reload_conf()` после `ALTER SYSTEM SET` изменение
  `deadlock_timeout`/`random_page_cost`/`temp_file_limit` видно сразу, но
  `archive_mode` и параметры Patroni из командной строки требуют рестарта.
- `patronictl restart walrus --role primary --force` может переключить лидера;
  поэтому зависимые действия (создание таблиц/функций, ожидание значения
  параметра, `pg_basebackup`) выполняются в том же shell-шаге после ожидания
  `pg_is_in_recovery() = false` и нужного значения `current_setting(...)`.

## 9. Новые SQL- и OPS-сценарии (id 106–142)

Добавлено 37 сценариев: 26 SQL (`sql-correctness`) и 11 OPS (`ops-incident`).
ID 106–121 и 123–130, 134, 140 — SQL-ловушки с объектами `walrus_jr_*`,
удаляемыми в `resolve`; 122, 131–133, 135–139, 141–142 — живые OPS-инциденты.
Новые сценарии не дублируют существующие: механизмы проверены на стенде и
сведены в таблицу ниже.

| id | title | механизм/проверка на стенде |
|---|---|---|
| 106 | `empty-month-total-shows-null` | `sum()` по пустой выборке возвращает `NULL`; нужен `coalesce(sum(...), 0)` |
| 107 | `report-fails-on-zero-orders` | деление на `count(*) = 0` даёт division by zero; нужен `NULLIF`/`CASE` |
| 108 | `archived-rows-return-to-report` | приоритет `AND` над `OR` без скобок пропускает `archived=true` при `status='active'` |
| 109 | `top-report-ranks-empty-values-first` | `ORDER BY NULLS FIRST` в представлении ставит пустые значения наверх (`DESC` по умолчанию и так даёт `NULLS FIRST`) |
| 110 | `exact-like-search-misses-code` | регистрозависимый `LIKE '%abc%'` не находит `ABC`; нужен `ILIKE` или нормализация |
| 111 | `search-for-percent-returns-extra-rows` | `%` и `_` в шаблоне `LIKE` — метасимволы; нужен `ESCAPE` |
| 112 | `table-not-found-after-quoted-migration` | `CREATE TABLE "Orders"` требует кавычки в запросах, иначе `relation "orders" does not exist` |
| 113 | `duplicate-emails-differ-by-case` | обычный `UNIQUE` различает `Ann@x` и `ann@x`; нужен `citext`/уникальный индекс по `lower(email)` |
| 114 | `monthly-charge-slips-to-28th` | арифметика дат с `+ interval '1 month'` от 31-го числа уходит на 28/30-е; нужен расчёт через первый день месяца |
| 115 | `daily-report-changes-with-client-timezone` | группировка по `created_at::date` зависит от `TimeZone` сессии; нужен явный `AT TIME ZONE`/UTC |
| 116 | `null-amount-passes-positive-check` | `CHECK (amount > 0)` пропускает `NULL`; нужен `NOT NULL` или `CHECK (amount IS NOT NULL AND amount > 0)` |
| 117 | `money-total-shows-extra-decimals` | агрегат `numeric` сохраняет масштаб слагаемых; округляйте `round(...::numeric, 2)` или используйте `money`-контракт |
| 118 | `transfer-leaves-balances-unbalanced` | два `UPDATE` без общей транзакции/проверки суммы оставляют дисбаланс; нужна атомарная транзакция |
| 119 | `invoice-numbers-have-gaps` | обычная sequence выдаёт номера с пропусками при rollback/конфликтах; для непрерывной нумерации нужен счётчик под блокировкой |
| 120 | `one-bad-row-rolls-back-entire-import` | один `INSERT ... SELECT` атомарен: duplicate key на строке откатывает весь импорт; нужен `ON CONFLICT`/фильтрация |
| 121 | `vacuum-fails-inside-migration-transaction` | `VACUUM` нельзя выполнять в транзакции/функции: `VACUUM cannot run inside a transaction block` |
| 122 | `database-drop-blocked-by-session` | `DROP DATABASE` при активной сессии падает `database is being accessed by other users`; нужен `WITH (FORCE)` или завершение сессии |
| 123 | `archive-update-touches-all-rows` | триггер `BEFORE UPDATE`/`UPDATE` без условия меняет все строки и плодит dead tuples; нужно условие `WHERE` |
| 124 | `daily-report-scans-full-table` | запрос без подходящего индекса или с функцией над колонкой идёт `Seq Scan`; нужен индекс/переписанное условие |
| 125 | `report-filters-by-second-index-column` | фильтр только по второму столбцу составного индекса не использует индекс; нужен отдельный индекс |
| 126 | `contains-search-scans-full-table` | `LIKE '%...%'`/`position()` не использует btree; нужен `pg_trgm` GIN или полнотекстовый поиск |
| 127 | `table-select-denied-for-schema` | `GRANT SELECT ON TABLE` не даёт `USAGE` на схему; нужен `GRANT USAGE ON SCHEMA` |
| 128 | `insert-denied-for-sequence` | `GRANT INSERT ON TABLE` не даёт прав на `serial`/`identity` sequence; нужен `GRANT USAGE, SELECT ON SEQUENCE` |
| 129 | `two-queries-see-different-totals` | два `SELECT` в `READ COMMITTED` видят разные снимки; нужна одна транзакция `REPEATABLE READ`/один запрос |
| 130 | `migration-cannot-alter-table` | `GRANT ALL ON TABLE` не делает роль владельцем: `ALTER TABLE` требует `OWNER`; нужен владелец или владелец схемы |
| 131 | `login-fails-with-correct-password` | истёкший `VALID UNTIL` даёт `password authentication failed` при верном пароле; нужно продлить срок роли |
| 132 | `login-succeeds-database-access-denied` | вход в сервер проходит, но `REVOKE CONNECT ON DATABASE` не даёт подключиться; нужен `GRANT CONNECT` |
| 133 | `remote-login-rejected-local-works` | правило `pg_hba.conf` пускает unix-сокет, но отклоняет `127.0.0.1`; нужна строка `host` для нужной сети/роли и reload |
| 134 | `extension-install-permission-denied` | `CREATE EXTENSION` требует суперпользователя/доверенного расширения, прав на схему и базу недостаточно |
| 135 | `slow-queries-missing-from-logs` | `ALTER SYSTEM SET log_min_duration_statement='-1'` отключает логирование медленных запросов; сервер пишет в stderr (`docker logs walrus-pgN`), базовое значение 500ms из `postgresql.conf` перекрыто |
| 136 | `pg-stat-statements-not-loaded` | `ALTER SYSTEM SET shared_preload_libraries='pg_prewarm'` + рестарт primary: расширение `pg_stat_statements` установлено, но запрос падает `pg_stat_statements must be loaded via shared_preload_libraries`. `pg_reload_conf()` только выставляет `pending_restart`; после `RESET` + рестарта снова `pg_stat_statements` |
| 137 | `backup-file-empty-after-pipeline` | пайплайн `pg_dump -d missing_db \| gzip > dump.sql.gz` без `pipefail` возвращает 0 `gzip`, скрипт пишет `ok`, а gzip-поток пуст; нужен `set -euo pipefail`/проверка кода `pg_dump` |
| 138 | `restore-duplicates-rows-into-existing-db` | `pg_dump --data-only --inserts` с явными `INSERT` применён к уже заполненной таблице: дубли; нужен `DROP/TRUNCATE` цели или дамп в пустую БД |
| 139 | `restore-fails-missing-owner-role` | custom-дамп содержит `ALTER TABLE ... OWNER TO`; после `DROP ROLE` `pg_restore -v` создаёт таблицу и данные, но пишет `role "..." does not exist` и возвращает 1; `--no-owner --no-acl` в чистую БД даёт код 0 |
| 140 | `csv-import-header-or-delimiter-wrong` | `COPY ... WITH (FORMAT csv, HEADER true, DELIMITER ';')` на файле без заголовка молча съедает первую строку данных `order_id=1`; импортируются только 2 и 3, лог пуст |
| 141 | `deleted-rows-do-not-free-disk` | 40000 строк (~23 MB) → `DELETE` 90% → `VACUUM (ANALYZE)` оставляет `pg_total_relation_size` ~23 MB при 4000 живых строках; `VACUUM FULL` сжимает до ~2.4 MB |
| 142 | `archive-command-fails-wal-fills` | `archive_mode=on`, `archive_command='cp %p <dir>/%f'`, каталог архива `root:root 700`: `failed_count` растёт, `last_failed_wal` заполнен, файлы `.ready` остаются, архив пуст; после `chown postgres` и `pg_switch_wal()` WAL уходят в архив |

Наблюдения по инструментам:

- `pg_dump -X` и `pg_restore -X` в PostgreSQL 16 не поддерживаются (ошибка
  недопустимого параметра); используйте `pg_dump -Fc`/`pg_restore -v` без `-X`.
  `psql -X` валиден.
- В `pg_stat_statements` проверка загруженности библиотеки даёт ошибку
  `pg_stat_statements must be loaded via shared_preload_libraries`; полезно
  смотреть `SELECT name, setting, source, pending_restart FROM pg_settings WHERE
  name='shared_preload_libraries'` на всех узлах.
- После рестарта primary через Patroni не делайте следующий шаг сразу с
  `target: primary`: в момент перехода лидера может не быть, и движок вернёт
  `node not found: не найден primary`. Объединяйте рестарт primary, ожидание
  `pg_is_in_recovery()=false`, рестарт реплик и проверку streaming в один
  shell-шаг (см. resolve id 136).
- `archive_mode` и `shared_preload_libraries` применяются только рестартом
  postmaster; `ALTER SYSTEM RESET` + `pg_reload_conf()` лишь выставляет
  `pending_restart`.
- `pg_restore` без `--exit-on-error` продолжает восстанавливать после ошибок,
  но возвращает код 1 и пишет предупреждение `errors ignored on restore`;
  детектор id 139 проверяет и текст ошибки роли, и наличие двух строк/чистый лог.
- `auto_explain`/`pg_prewarm` есть на стенде, но `pg_prewarm` не установлен
  расширением; для id 136 выбран `pg_prewarm` как безопасная замена
  `shared_preload_libraries`, чтобы не ломать старт пустым значением.
- `log_destination=stderr`, `logging_collector=off`: записи о медленных
  запросах id 135 видны в `docker logs walrus-pgN` после `pg_reload_conf`.

## 10. Новые SQL- и OPS-сценарии (id 143–179)

Добавлено ещё 37 сценариев того же уровня `middle`: 26 SQL (`sql-correctness`)
и 11 OPS (`ops-incident`). SQL-ловушки используют отдельные схемы
`walrus_mid_*`, удаляемые в `resolve`; OPS-сценарии настраивают параметры ролей,
баз, глобальные GUC, RLS-представление, пароль роли и лимиты подключений.
Механизмы не пересекаются с id 1–142.

| id | title | механизм/проверка на стенде |
|---|---|---|
| 143 | `batch-import-repeated-key-fails` | одна команда `INSERT ... ON CONFLICT DO UPDATE` не может изменить строку дважды при двух входных строках с одним ключом; нужна дедупликация пачки до последней ревизии |
| 144 | `customer-delete-blocked-by-orders` | `FOREIGN KEY ... ON DELETE SET NULL` конфликтует с `NOT NULL` на `orders.customer_id`; удаление блокируется, нужен nullable столбец |
| 145 | `created-order-invisible-in-view` | простое представление без `WITH CHECK OPTION` принимает строку вне фильтра, и она исчезает из представления; нужен `WITH CHECK OPTION` |
| 146 | `new-order-status-missing-after-migration` | `ALTER TYPE ... ADD VALUE` и использование нового значения в одной транзакции дают `55P04`; нужны две транзакции |
| 147 | `sales-matview-refresh-fails` | `REFRESH MATERIALIZED VIEW CONCURRENTLY` требует уникальный индекс без выражений и `WHERE`; без него ошибка обновления |
| 148 | `february-events-cannot-be-saved` | диапазонное секционирование без секции февраля и без `DEFAULT` даёт `no partition ... found for row`; нужна новая секция |
| 149 | `invoice-items-out-of-order` | `string_agg(item, ', ')` без `ORDER BY` следует физическому порядку строк; нужен `ORDER BY line_no` |
| 150 | `new-ticket-id-collides-after-wrap` | последовательность с `MAXVALUE 3 CYCLE` после 3 выдаёт 1 и конфликтует с PK; нужны `NO CYCLE`, новый максимум и `setval` |
| 151 | `profile-update-drops-address` | оператор `jsonb \|\|` объединяет только верхний уровень и затирает вложенный `address`; нужно точечное обновление `jsonb_set` |
| 152 | `article-publish-hits-stack-depth` | `AFTER UPDATE`-триггер обновляет ту же таблицу и рекурсивно вызывает себя; нужен триггер только на изменяемый столбец |
| 153 | `top-scores-scan-full-table` | индекс `(score DESC)` даёт `NULLS FIRST`, а запрос просит `NULLS LAST`; нужен индекс `(score DESC NULLS LAST)` |
| 154 | `tag-lookup-scans-full-table` | GIN-класс `jsonb_path_ops` не поддерживает оператор `?`; нужен класс `jsonb_ops` |
| 155 | `employee-report-fails-on-duplicate-row` | скалярный подзапрос возвращает несколько сотрудников одного отдела и падает `more than one row`; нужен `ORDER BY ... LIMIT 1` |
| 156 | `shipment-insert-through-report-fails` | представление с `JOIN` неавтоматически обновляемо; нужен `INSTEAD OF INSERT`-триггер |
| 157 | `org-chart-query-hangs-on-cycle` | рекурсивный CTE с `UNION ALL` без защиты от цикла `parent_id` крутится до `statement_timeout`; нужен массив пути |
| 158 | `invoice-total-column-not-added` | generated-столбец нельзя вычислять через другой generated-столбец; нужна формула по базовым столбцам |
| 159 | `age-check-shows-wrong-years` | разность годов не учитывает месяц и день рождения; нужен `date_part('year', age(...))` |
| 160 | `weekly-report-shows-previous-week` | `date_trunc('week')` использует понедельник ISO, а компания начинает неделю с воскресенья; нужен сдвиг даты на день |
| 161 | `latest-delivery-query-fails` | `DISTINCT ON (order_id)` требует `ORDER BY`, начинающийся с `order_id`; нужен `ORDER BY order_id, delivered_at DESC` |
| 162 | `pending-shipments-query-fails` | `FOR UPDATE` на nullable стороне `LEFT JOIN` запрещён; нужен `FOR UPDATE OF o` |
| 163 | `reservation-upsert-rejected` | `ON CONFLICT` не принимает `DEFERRABLE`-ограничение как арбитр; нужно пересоздать ограничение без `DEFERRABLE` |
| 164 | `queued-event-missing-after-insert` | `ON CONFLICT DO NOTHING RETURNING id` возвращает `NULL` при конфликте; нужен `DO UPDATE ... RETURNING` |
| 165 | `catalog-migration-cannot-drop-column` | `DROP COLUMN` блокируется зависимым представлением; нужно удалить и пересоздать представление без столбца |
| 166 | `event-report-query-fails-after-migration` | `CREATE OR REPLACE VIEW` не может сменить тип столбца с `integer` на `numeric`; нужно `DROP VIEW` и `CREATE VIEW` |
| 167 | `year-end-report-splits-week` | `to_char(..., 'YYYY-"W"IW')` смешивает календарный год с ISO-неделей; нужен ISO-год `IYYY` |
| 168 | `russian-search-finds-no-articles` | конфигурация `english` не стеммит русские словоформы; нужна `russian` и в документе, и в запросе |
| 169 | `table-changes-not-counted` | глобальный `track_counts=off` обнуляет счётчики изменений таблиц; нужен `ALTER SYSTEM RESET` + reload |
| 170 | `application-queries-missing-from-statistics` | у роли `pg_stat_statements.track='none'` скрывает её запросы; нужно сбросить параметр роли |
| 171 | `retired-role-cannot-be-dropped` | `DROP ROLE` блокируется владением таблицей и привилегиями; нужны `DROP OWNED BY` и затем `DROP ROLE` |
| 172 | `replica-reads-miss-fresh-write` | на обеих репликах `recovery_min_apply_delay='60s'`, чтение отстаёт от записи; `inject` ждёт распространения схемы, детектор проверяет строку и задержку |
| 173 | `session-details-empty-while-running` | глобальный `track_activities=off` скрывает текущие запросы сессий; нужен `ALTER SYSTEM RESET` + reload |
| 174 | `view-shows-other-tenant-tickets` | представление без `security_invoker` читает таблицу с RLS от имени владельца и показывает чужие строки; нужен `security_invoker=true` |
| 175 | `reader-still-denied-after-grant` | `GRANT` от роли без `GRANT OPTION` лишь предупреждает и не выдаёт доступ; нужен грант с `WITH GRANT OPTION` или от владельца |
| 176 | `parallel-update-hits-serialization-error` | роль по умолчанию в `serializable` получает ошибки сериализации при параллельных обновлениях; нужно сбросить параметр роли |
| 177 | `legacy-app-cannot-authenticate` | роль с MD5-хешем пароля не проходит `scram-sha-256` в `pg_hba.conf`; нужно задать пароль заново под текущий метод |
| 178 | `checkout-update-cancelled-by-lock-timeout` | у роли `lock_timeout='200ms'`, и обновление отменяется при ожидании блокировки; нужно сбросить параметр роли |
| 179 | `app-cannot-connect-new-database` | `CONNECTION LIMIT 1` на базе занят постоянным держателем, новый клиент получает `too many connections`; нужно снять лимит |

Наблюдения по инструментам:

- В id 172 `recovery_min_apply_delay` включается только после того, как схема и
  таблица уже применились на обеих репликах; иначе задержка откладывает и DDL,
  и детектор ложно срабатывает на отсутствие таблицы. `inject` сначала сбрасывает
  задержку и ждёт применения, потом включает её снова.
- У MD5-проверки пароля `rolpassword` начинается с `md5`, поэтому проверять
  префикс нужно `left(rolpassword, 3) = 'md5'`, а не `left(..., 4)`.
- `ALTER SYSTEM` и `SET`-параметры ролей применяются без рестарта, но
  `ALTER SYSTEM` нельзя выполнять в одном `-c` с другим оператором: psql
  завернёт их в транзакцию. Используйте отдельные команды или heredoc без
  `ON_ERROR_STOP` вокруг транзакции.
- После живых проверок ролей/баз/представлений убирайте `walrus_mid_*`
  объекты и фоновых держателей соединений; `resolve` каждого сценария делает
  это сам, но ручной ремонт должен завершаться штатным `done`/`giveup`.
