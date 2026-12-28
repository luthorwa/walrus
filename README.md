<p align="center">
  <picture>
    <source media="(prefers-color-scheme: dark)" srcset="assets/logo/walrus-logo-dark.svg">
    <img src="assets/logo/walrus-logo-horizontal.svg" alt="Walrus" width="420">
  </picture>
</p>

# Walrus

[![CI](https://github.com/luthorwa/walrus/actions/workflows/ci.yml/badge.svg?branch=main)](https://github.com/luthorwa/walrus/actions/workflows/ci.yml)

Walrus — локальный тренажёр для PostgreSQL DBA. Он поднимает в Docker настоящий
кластер: три узла PostgreSQL 16 под Patroni, три etcd, HAProxy и PgBouncer.
Сценарий сам вносит неисправность, вы диагностируете и чините стенд руками.
`hint` даёт подсказку, `done` проверяет результат, `giveup` показывает разбор
и откатывает изменения.

В комплекте 179 сценариев: SQL-ловушки, инциденты на кластере, PgBouncer,
HAProxy и DCS/Patroni.

## Что нужно

- Docker Engine или Docker Desktop с плагином `docker compose` v2 (нужен
  `docker compose --wait`).
- macOS `amd64`/`arm64` или Linux `amd64`/`arm64`. Нативный Windows, WSL2 и
  rootless Docker/Podman не поддерживаются.
- 4 ГБ ОЗУ минимум (8 ГБ комфортно), 2 CPU, 5–10 ГБ свободного диска.
- Сеть при первом запуске — скачать образы и бинарник. Go нужен только для
  сборки из исходников.
- Свободные порты на `127.0.0.1`: `5432–5434`, `5000`, `5001`, `6432`,
  `8080`, `8008–8010`, `2379`, `12379`, `22379`, `7000` и peer-порты etcd
  `2380`, `12380`, `22380`. На macOS порт `5000` иногда занимает AirPlay
  Receiver — его нужно выключить в настройках.

Все порты публикуются только на loopback. Стенд не виден из локальной сети.

## Установка и запуск

Скачайте бинарник для своей ОС/архитектуры из GitHub Releases
(`walrus-darwin-amd64`, `walrus-darwin-arm64`, `walrus-linux-amd64`,
`walrus-linux-arm64`), сделайте исполняемым и запустите:

```bash
chmod +x walrus-darwin-arm64
./walrus-darwin-arm64 start
```

Релизный бинарник при первом запуске сам скопируется в `~/.local/bin/walrus`
и добавит каталог в `PATH` (`~/.zshrc`, `~/.bashrc` или `~/.profile`). После
этого откройте новый терминал и пользуйтесь командой `walrus`:

```bash
walrus start
walrus status
```

Без запуска стенда установить CLI можно так:

```bash
./walrus-darwin-arm64 install
```

`walrus start` проверяет Docker и `docker compose`, скачивает готовые образы
(если их нет — собирает локально из встроенных ассетов), поднимает контейнеры,
ждёт здоровый кластер и печатает адрес веб-интерфейса:
`http://127.0.0.1:8080/`. Повторный запуск идемпотентен. Флаги `--build` и
`--pull` явно пересобирают или загружают образы.

Обновление скачанного бинарника:

```bash
walrus update --check   # проверить наличие новой версии
walrus update           # скачать, сверить SHA-256 и заменить бинарник
walrus update --force   # переустановить даже текущую версию
```

Ярлык на рабочем столе (запускает стенд, терминал и браузер):

```bash
walrus desktop install
walrus desktop remove
```

Из исходников (нужен Go из `go.mod`):

```bash
make install                         # в GOBIN или GOPATH/bin
make install BINDIR=/usr/local/bin   # в конкретный каталог
make update                          # git pull --ff-only + установка в ~/.local/bin
make update LOCALBINDIR=/usr/local/bin
make build                           # ./walrus
make dist                            # dist/walrus-<os>-<arch>.tar.gz
```

Сценарии встроены в бинарник. Внешний каталог ищется в таком порядке:
`--scenarios-dir`, `WALRUS_SCENARIOS_DIR`, `./scenarios`, `scenarios` рядом с
бинарником, затем встроенная копия в `~/.walrus/scenarios/<hash>`. Явный
каталог нужен только для разработки и правок.

## Быстрый старт

```bash
walrus start
walrus list
walrus run 68
```

Во втором терминале подключитесь к стенду (пароль `walrus`):

```bash
psql -h 127.0.0.1 -p 5432 -U postgres -d postgres
```

`5432` — это `pg1`, primary может быть на `5432`, `5433` или `5434`. Удобнее
ходить через HAProxy на `5000` (всегда текущий primary) или проверить роль
запросом `SELECT pg_is_in_recovery();`.

В терминале с `walrus run` доступны команды:

- `hint` — следующая подсказка;
- `done` — проверить, ушёл ли симптом;
- `giveup` — показать все подсказки и разбор, затем выполнить `resolve`;
- `quit` или Ctrl+C — прервать попытку.

`done` запускает повторную проверку детектора. Он не выполняет `resolve`:
считается, что стенд уже починен руками. Если подтвердить зачёт на всё ещё
сломанном стенде, он останется сломанным. `giveup` печатает подсказки и
`solution` и восстанавливает стенд.

После Ctrl+C Walrus спрашивает, восстанавливать ли стенд. Если отказаться,
сессия останется `in_progress`, и следующий `walrus run` предложит
`continue` / `reset` / `giveup`. `hint` сохраняется сразу, поэтому `continue`
продолжает нумерацию подсказок и считает время от исходного старта.

Полный сброс стенда:

```bash
walrus reset
```

Это `docker compose down -v` и заново `up -d`: данные PostgreSQL/etcd и
конфиги контейнеров удаляются. История попыток и рекорды в
`~/.walrus/state.db` сохраняются. Активная сессия при этом закрывается как
`reset`.

## CLI

| Команда | Назначение |
|---|---|
| `walrus list` | Список сценариев и лучших времён |
| `walrus run <id\|title\|random>` | Запустить сценарий |
| `walrus connect <узел> [-- команда]` | Shell или команда в контейнере стенда |
| `walrus start [--build\|--pull]` | Поднять стенд и веб-интерфейс |
| `walrus stop` | Остановить контейнеры, сохранив данные |
| `walrus restart` | `stop` + `start` с ожиданием готовности |
| `walrus status [--json]` | Docker, контейнеры, Patroni, etcd, веб, активная сессия |
| `walrus reset` | Пересоздать стенд с нуля |
| `walrus lint [id\|title]` | Эвристические предупреждения по сценариям |
| `walrus update [--check\|--force]` | Обновить бинарник из GitHub Releases |
| `walrus desktop install\|remove` | Ярлык на рабочем столе |
| `walrus install` | Установить бинарник в `~/.local/bin` и настроить `PATH` |
| `walrus version` | Версия, commit, дата сборки |

`status` возвращает `0`, если стенд здоров, `1` — если остановлен или
деградирован, `2` — если Docker недоступен. `list`, `lint` и `status` работают
без запущенного Docker; остальные команды при выключенном Docker выдают
понятную ошибку.

### `walrus list`

Печатает таблицу `ID`, `TITLE`, `CATEGORY`, `DESCRIPTION`, `BEST`. В `BEST`
будет `-` или лучшее время с числом использованных подсказок, например
`2m3s (0 подсказок)`.

Сценарии сгруппированы по категориям: SQL → OPS → PgBouncer → HAProxy → DCS.
Внутри группы — по возрастанию ID; неизвестные категории идут после известных
по алфавиту, сценарии без категории — в конце. ID — стабильный адрес
сценария, а не позиция в выводе.

### `walrus run`

Запуск по числовому ID или `title`:

```bash
walrus run 68
walrus run replication-lag
walrus run random
```

Для `random` можно указать грейд и категорию в любом порядке и ограничить
выборку по наличию рекорда:

```bash
walrus run random junior
walrus run random junior Ops
walrus run random SQL senior
walrus run random Pooling --unresolved
walrus run random --resolved
```

Флаги `-r`/`--resolved` и `-u`/`--unresolved` взаимоисключающие и работают
только с `random`. Категории нормализуются по регистру, пробелам,
подчёркиваниям и простому множественному числу; короткие имена — `SQL`, `OPS`,
`PGBOUNCER`, `HAPROXY`, `DCS`, полные значения — в YAML. `title: random`
зарезервирован, такой сценарий запускается только по ID.

После `inject` и `detect` Walrus печатает ID, `title` и `description` и ждёт
команды. При `done` повторная проверка длится не дольше 60 секунд (таймаут
выводится из `detect`, обычно 30–45 секунд). Прогресс-анимация включается
только в TTY; в пайпе и CI остаётся обычный текст. Отладочные сообщения движка
включаются переменной `WALRUS_DEBUG=1`.

### `walrus connect`

Короткие имена: `pg1`–`pg3`, `dcs1`–`dcs3`, `etcd`, `patroni`, `haproxy`,
`pgbouncer`, `web`. Полное имя контейнера (`walrus-pg1`) тоже принимается.
После `--` можно передать свою команду.

```bash
walrus connect pg1
walrus connect pg1 -- psql -U postgres
walrus connect etcd                 # статус всех трёх etcd + shell на лидере
walrus connect patroni              # patronictl list + shell на лидере
walrus connect haproxy              # статус бэкендов + shell
walrus connect pgbouncer            # admin-консоль psql
walrus connect pgbouncer -- bash    # shell в контейнере пула
```

По умолчанию для `pgN`/`dcsN`/`web` запускается `bash`. Для `pgbouncer`
открывается admin-консоль `psql -h 127.0.0.1 -p 6432 -U walrus_admin -d pgbouncer`
с уже подставленным `PGPASSWORD` (`SHOW POOLS`, `RELOAD`, `KILL` и т.д.).
`etcd` и `patroni` — псевдо-узлы: команда находит текущего лидера, печатает
сводку и открывает shell в его контейнере. Если лидер не определён, остаётся
на резервном узле и пишет об этом.

### Общие флаги и переменные

| Флаг | По умолчанию | Назначение |
|---|---|---|
| `--scenarios-dir` | автопоиск / встроенные | Каталог со сценариями |
| `--state-db` | `~/.walrus/state.db` | SQLite с историей и активной сессией |
| `--project-dir` | репозиторий / рядом с бинарником / встроенные ассеты | Каталог стенда с `docker-compose.yml` |
| `--node name=port` | `5432/5433/5434` для `pg1..3` | Переопределить хостовый порт узла (можно несколько раз) |

Переменные: `WALRUS_SCENARIOS_DIR`, `WALRUS_PROJECT_DIR`,
`WALRUS_DEBUG=1` (отладочный вывод движка и Docker-адаптера),
`WALRUS_UPDATE_URL` (подмена URL GitHub API для тестов обновления).

## Стенд

| Компонент | Контейнеры | Доступ с хоста (`127.0.0.1`) |
|---|---|---|
| PostgreSQL 16 + Patroni | `walrus-pg1`, `walrus-pg2`, `walrus-pg3` | SQL `5432/5433/5434`, REST Patroni `8008/8009/8010` |
| etcd | `walrus-dcs1`, `walrus-dcs2`, `walrus-dcs3` | Клиент `2379/12379/22379`, peer `2380/12380/22380` |
| HAProxy | `walrus-haproxy` | `5000` — primary, `5001` — реплики, `7000` — stats |
| PgBouncer | `walrus-pgbouncer` | `6432` — transaction pooling поверх `haproxy:5000` |
| Веб-интерфейс | `walrus-web` | `8080` |

DCS, Patroni, HAProxy и PgBouncer собраны из одного образа — роль задаётся
аргументом `CMD` (`dcs`, `patroni`, `haproxy`, `pgbouncer`). Веб-сервер
`walrus-web` собирается отдельным образом. Внутри стенда есть `psql`,
`patronictl`, `etcdctl`, `pgrep`/`pkill`, `tcpdump`, `jq`. `patronictl`
работает без `-c`: путь к конфигу задан через
`PATRONICTL_CONFIG_FILE=/etc/patroni/patroni.yml`. Сеть `walrus-net`,
адресация по Docker DNS, статических IP нет.

### Учётные данные

| Роль | Пароль | Права и назначение |
|---|---|---|
| `postgres` | `walrus` | Superuser, им подключается CLI |
| `replicator` | `walrus` | Stream-репликация и `pg_basebackup` |
| `walrus_admin` | `walrus_admin` | `CREATEROLE`, `CREATEDB`, член `pg_monitor`; учебная роль и admin-консоль PgBouncer |
| `walrus_pgbouncer_auth` | `walrus_pgbouncer_auth` | Служебная роль `auth_query` PgBouncer |

База — `postgres`. Пароли учебные, стенд не предназначен для публичного
доступа.

### Подключение и имена

```bash
psql -h 127.0.0.1 -p 5000 -U postgres -d postgres   # HAProxy -> текущий primary
psql -h 127.0.0.1 -p 5001 -U postgres -d postgres   # HAProxy -> реплики
psql -h 127.0.0.1 -p 5432 -U postgres -d postgres   # pg1 напрямую
PGPASSWORD=walrus_admin psql -h 127.0.0.1 -p 6432 -U walrus_admin -d pgbouncer
```

Не путайте два пространства имён:

- Docker-контейнер и `target` для `docker exec` — `walrus-pg1`, `walrus-pg2`,
  `walrus-pg3`;
- член кластера Patroni и `application_name` в `pg_stat_replication` — `pg1`,
  `pg2`, `pg3`, без префикса `walrus-`.

В SQL `application_name = 'walrus-pg1'` не даст ошибку — он просто не найдёт
строк. В сценариях `target` также понимает `primary` и `replica` (резолвятся
в момент выполнения) и псевдо-узел `pgbouncer` (SQL идёт на `localhost:6432`,
shell — в `walrus-pgbouncer`). Для явного обращения к etcd и HAProxy
используются полные имена `walrus-dcsN` и `walrus-haproxy`.

## Веб-интерфейс

`walrus start` поднимает `walrus-web` на `http://127.0.0.1:8080/`.

- Каталог сценариев с поиском, фильтрами по категории, уровню и статусу,
  группировкой SQL → OPS → PgBouncer → HAProxy → DCS и кнопкой случайного
  сценария. Есть страницы `/catalog` и `/scenario/<id>` с подсказками,
  разбором и личным рекордом.
- Терминал на xterm.js: вкладка сценария повторяет диалог CLI
  (`run` → `hint` / `done` / `giveup`), диагностические вкладки дают PTY внутри
  контейнера `walrus-web` с доступом к `psql`, `walrus connect`, `walrus list`.
  Кнопки `pg1`–`pg3`, `patroni`, `etcd`, `pgbouncer`, `haproxy` в шапке
  открывают соответствующую диагностику.
- Активная сессия одна для CLI и веба. Инвариант держит уникальный индекс
  `sessions_single_active_idx` в SQLite, поэтому вторая вкладка или второй
  процесс видят ту же сессию и выбор `continue` / `reset` / `giveup`.

Локальная сборка веб-сервера:

```bash
make web-deps                      # один раз: скачать xterm.js в web/vendor
make web                           # ./walrus-web
./walrus-web -scenarios-dir scenarios
```

Статика веб-клиента запекается в Docker-образ `walrus-web`. После правок
`cmd/walrus-web/web/` пересоберите и пересоздайте контейнер.

> **Безопасность.** У веб-интерфейса нет аутентификации. Любой, кто дотянется
> до порта, может запускать сценарии, ломать и сбрасывать стенд, видеть сессии
> и получить диагностический shell в контейнере с `/var/run/docker.sock` — то
> есть фактически root на хосте. Поэтому порт зафиксирован как
> `127.0.0.1:8080:8080`, как и остальные порты стенда. Не меняйте привязку на
> `0.0.0.0` и не пробрасывайте порт наружу без reverse proxy с
> аутентификацией. Проверки `Origin`, loopback-`Host` и same-origin для
> отмены защищают только от межсайтовых запросов, но не заменяют
> аутентификацию. В диагностической вкладке `walrus run`, `reset` и другие
> изменяющие команды отключены через `WALRUS_READONLY=1`.

## Сценарии

| Категория | Значение `category` | ID | Кол-во | Что внутри |
|---|---|---|---:|---|
| SQL | `sql-correctness` | 1–67, 106–121, 123–130, 134, 140, 143–168 | 119 | Ловушки в SQL, схеме, индексах, правах и статистике. `inject` создаёт объекты `walrus_*` на primary, `resolve` удаляет их. Кластер целиком не ломается |
| OPS | `ops-incident` | 68–79, 98–105, 122, 131–133, 135–139, 141–142, 169–179 | 42 | Живые инциденты: репликация, блокировки, слоты, `max_connections`, параметры PostgreSQL и архивация WAL, роли и лимиты, синхронная репликация, wraparound, логирование, резервное копирование и восстановление |
| PgBouncer | `connection-pooling` | 80–87 | 8 | Пулы и лимиты PgBouncer: `client_idle_timeout`, `max_client_conn`, `max_db_connections`, исчерпание пула, `query_wait_timeout`, `server_idle_timeout`, session state, `auth_query` |
| HAProxy | `haproxy` | 88–91 | 4 | Сломанный health-check primary, перепутанная маршрутизация `5000`/`5001`, слишком маленький `timeout server` |
| DCS | `dcs` | 92–97 | 6 | etcd member/quorum, Patroni maintenance mode, недоступный REST API, неприменённый конфиг, лишний слот репликации |

Полный список с описаниями даёт `walrus list`, файлы лежат в
`scenarios/*.yaml`. В PgBouncer-сценариях прямые подключения к PostgreSQL
продолжают работать — инцидент виден только через `6432`. В HAProxy-сценариях
меняется `/etc/haproxy/haproxy.cfg`, откат проверяет конфиг через `haproxy -c`
и делает reload. В DCS-сценариях затрагиваются etcd и Patroni; живое поведение
и найденные ловушки описаны в `scenarios/NOTES.md`.

### Сценарий 97: `patroni-recreates-replication-slot`

На primary есть неактивный физический слот `extra_replication_slot`. Он
описан в DCS Patroni, поэтому `SELECT pg_drop_replication_slot(...)` удаляет
слот только на несколько секунд — Patroni создаёт его снова на следующем
HA-цикле. Убирать нужно описание из конфигурации Patroni:

```bash
patronictl edit-config walrus -s slots.extra_replication_slot=null --force
patronictl reload walrus --role primary --force
```

Детектор проверяет оба признака: слот в `pg_replication_slots` и запись
`slots.extra_replication_slot` в `patronictl show-config`. Поэтому одного
`pg_drop_replication_slot()` недостаточно для ложного `done`. Не путайте с
id 75 `orphaned-replication-slot`: там слот создан вручную и лечится обычным
`pg_drop_replication_slot`.

## Как добавить или поправить сценарий

Перед правкой YAML прочитайте `scenarios/README.md` и `scenarios/NOTES.md`,
после — выполните `walrus lint <id|title>`. Загрузчик читает только
`*.yaml`/`*.yml` в корне `scenarios/` (без рекурсии) и отклоняет дубли `id`,
`title` и ошибки структуры.

Основные поля:

| Поле | Обязательно | Смысл |
|---|---|---|
| `id` | да | Стабильный положительный ID. Существующие номера не меняются; новый сценарий берёт минимальный свободный номер или `max(id)+1` |
| `title` | да | Уникальный slug; ключ сессий и рекордов в SQLite. Переименование теряет историю. `random` зарезервирован |
| `description` | да | Симптом и точка входа, без раскрытия причины и решения |
| `solution` | да | Разбор: почему возникает, как исправить, как не допустить, полезные команды |
| `category` | нет | `sql-correctness`, `ops-incident`, `connection-pooling`, `haproxy`, `dcs` |
| `grade` | нет | `junior`, `middle`, `senior` |
| `inject` | да, ≥1 | Шаги поломки, выполняются по порядку, первая ошибка останавливает сценарий |
| `detect` | да, ≥1 | Условия симптома, опрашиваются параллельно, срабатывание любого — успех (OR) |
| `hints` | нет | Подсказки по команде `hint` |
| `resolve` | обычно да | Шаги отката, выполняются все (best-effort) |

`Step` (`inject`/`resolve`): `type: shell|sql`, `target`, `cmd` для shell или
`query` для sql. `Detect`: `type: sql|shell`, `target`, `query`/`cmd`, ровно
одно из `expect`/`expect_not`, обязательный `poll_interval` (> 0) и
необязательный `timeout` (`0` или не указан — без таймаута).

Что ломает сценарии чаще всего:

- `target: primary`/`replica` резолвится заново перед каждым шагом и каждым
  детектором. В `resolve` перечисляйте `walrus-pg1`/`walrus-pg2`/`walrus-pg3`
  явно, иначе повторный резолв может выбрать другую реплику.
- В SQL — `pg1`/`pg2`/`pg3`; в `docker exec` и явных `target` —
  `walrus-pg1`/`walrus-pg2`/`walrus-pg3`.
- Shell-детектор должен печатать `true`/`false` и выходить с кодом `0` даже
  когда симптом отсутствует. Ненулевой код считается ошибкой детектора.
- `pgrep`/`pkill -f` маскируйте классом символов: `pgrep -f '[w]alreceiver'`,
  иначе команда найдёт собственную обёртку `sh -c`. Помните, что `pgrep`
  возвращает `1` при отсутствии процесса — добавляйте `|| true` или
  `|| echo 'not found'`.
- `type: sql` выполняет один запрос и возвращает соединение в пул. Для
  долгоживущей транзакции запускайте `psql` в фоне через `setsid` с
  редиректом stdout/stderr в файл из shell-шага; `pg_sleep` внутри шага
  блокирует `inject`.
- `SIGSTOP` не рвёт TCP-сессию. Признак заморозки — застывший `reply_time`
  (порог больше `wal_receiver_status_interval`, обычно 15 секунд). Помните,
  что `wal_sender_timeout=60s` разорвёт соединение и симптом исчезнет сам.
- Параметры вроде `max_connections`, которые Patroni передаёт через командную
  строку, не меняются через `ALTER SYSTEM`. Используйте
  `patronictl edit-config` и ждите `pending_restart`. Для параметров из
  `postgresql.conf` (`shared_buffers`, `autovacuum`,
  `synchronous_standby_names` и т.п.) `ALTER SYSTEM` работает — проверяйте
  `pg_settings.source`.
- PgBouncer-конфиг правится в `/etc/pgbouncer/pgbouncer.ini`, после чего нужны
  `chown postgres:postgres`, `chmod 0640` и `RELOAD`; правки теряются при
  перезапуске контейнера, entrypoint перерисовывает конфиг из шаблона.
  `SHOW ...` работает только в admin-консоли (`-d pgbouncer`), поэтому такие
  детекторы пишутся как `type: shell`.

`walrus lint` проверяет типовые ошибки: `application_name = 'walrus-pgN'`,
незамаскированный `pgrep/pkill -f` и эвристику для неагрегатного детектора на
`replica`. Предупреждения не блокируют запуск сценария.

## Состояние и данные

История хранится в SQLite на хосте: `~/.walrus/state.db`. Внутри таблицы
`sessions` (`in_progress`, `solved`, `gave_up`, `reset`, время, число подсказок)
и `best_times` (рекорд и число подсказок). `walrus reset` и
`docker compose down -v` историю не удаляют. Для экспериментов можно задать
отдельную базу: `--state-db /tmp/walrus-test.db`.

Служебные каталоги: `~/.walrus/stand/<hash>` (развёрнутый compose и исходники)
и `~/.walrus/scenarios/<hash>` (встроенные сценарии). Старые версии после
обновления чистятся автоматически. Логи контейнеров ограничены `10m × 3`
(не больше 30 МБ на контейнер).

Одновременно может быть только одна активная сессия; это гарантирует
уникальный индекс в SQLite, а не проверка в коде. CLI и `walrus-web`
используют одну и ту же базу: веб монтирует `${HOME}/.walrus` в `/data`.

## Разработка и проверки

```bash
gofmt -l .                     # должно быть пусто
go vet ./...
go build ./...
CGO_ENABLED=0 go build ./...   # отдельная проверка сборки без cgo
go test ./... -count=1 -race
```

Интеграционные тесты Docker-клиента требуют поднятого стенда:

```bash
go test ./internal/docker/... -tags=integration -v -count=1
```

Деструктивный сетевой тест включается отдельно и запускается только вручную:
`WALRUS_TEST_NETWORK=1 go test ./internal/docker/... -tags=integration -run ...`.

E2E-прогон всех сценариев:

```bash
go build -trimpath -o walrus ./cmd/walrus
./scripts/ci/e2e-scenarios.sh
```

Скрипт для каждого ID запускает `walrus run <id>` с временной `--state-db`,
подаёт `giveup` в stdin, проверяет строку `обнаружена проблема`, статус
`gave_up` и здоровый кластер после отката. Для отладки:
`E2E_IDS="66 67"`, `E2E_REPEAT_IDS`, `E2E_REPEAT_COUNT` (по умолчанию id 81
повторяется 5 раз). Не запускайте e2e и integration одновременно — они
меняют один стенд. После изменений Go пересоберите `./walrus`.

CI описан в [`.github/workflows/ci.yml`](.github/workflows/ci.yml):
`lint-and-unit` на Ubuntu и macOS выполняет `gofmt`, `vet`, сборку с cgo и
без, тесты с `-race`; `cross-build` собирает CLI под четыре платформы;
`stand-smoke` запускает Docker-стенд, integration-тесты и e2e на `main`,
вручную и на PR, затрагивающих `scenarios/**`, `internal/engine/**`,
`internal/runner/**`, `provisioning/**`, `docker-compose.yml` или
`cmd/walrus-web/Dockerfile`. Релиз `.github/workflows/release.yml` по тегу
`v*` собирает четыре бинарника и `checksums.txt`, публикует multi-arch образы
в GHCR и только затем создаёт GitHub Release.

Структура репозитория:

```text
cmd/walrus/           CLI (cobra): list, run, connect, start, reset, lint...
cmd/walrus-web/       веб-сервер: REST, WebSocket, xterm.js
internal/engine/      автомат inject → detect → hint/done → resolve
internal/runner/      общий интерактивный цикл CLI и веба
internal/docker/      Docker Engine API + pgx
internal/store/       SQLite-состояние
internal/scenario/    загрузка, валидация и lint YAML
scenarios/            сценарии *.yaml, README.md и NOTES.md
provisioning/         Ansible-роли и Docker-образ стенда
scripts/ci/           e2e-прогон
docker-compose.yml    описание стенда
```

## Если что-то не работает

- **`docker` не найден на macOS.** Добавьте в текущую сессию:
  `export PATH="/Applications/Docker.app/Contents/Resources/bin:$PATH"`.
  `walrus start` также ищет Docker Desktop в этом каталоге сам.
- **Порт `5000` занят.** Часто это AirPlay Receiver в macOS: выключите его в
  System Settings → General → AirDrop & Handoff.
- **Стенд остался сломанным после прерванной попытки.** Сначала посмотрите
  `walrus status --json` и `WALRUS_DEBUG=1 walrus run ...`; если проще начать
  с нуля — `walrus reset`. История попыток сохранится.
- **Зависла активная сессия.** `walrus run` предложит `continue` / `reset` /
  `giveup`; `walrus reset` закроет её как `reset` вместе с пересозданием
  стенда.
- **Первый запуск не скачивает образы.** Проверьте доступ к `ghcr.io` и
  `docker compose version`; `walrus start --build` соберёт образ локально
  (нужна сеть для базовых образов и пакетов).
