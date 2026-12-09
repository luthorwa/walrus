#!/usr/bin/env bash
# E2E-прогон всех сценариев из scenarios/*.yaml.
#
# Для каждого id:
#   1. запускаем `walrus run <id>` с отдельной временной state-db;
#   2. в stdin сразу отправляем `giveup` — Prompter читает stdin через
#      bufio.Scanner, поэтому обычная строка ввода работает без TTY;
#   3. проверяем exit code 0, что симптом действительно обнаружен и что
#      сессия закрыта как gave_up;
#   4. ждём, пока контейнеры снова станут healthy (healthcheck-и compose) и
#      кластер вернётся в состояние 1 Leader + 2 streaming Replica.
#
# Сценарии из E2E_REPEAT_IDS прогоняются E2E_REPEAT_COUNT раз (по умолчанию
# id 67 пять раз). У него inject и detect зависят от таймингов: при неудачном
# старте клиентов остаётся свободный слот, detect проходит и ложно сообщает
# "симптом не обнаружен". Одного прогона недостаточно, чтобы это ловить.
#
# Для локальной отладки можно ограничить список: E2E_IDS="66 67".
#
# Скрипт рассчитан на запуск из корня репозитория после `docker compose up -d`.
# Его же запускает job stand-smoke в .github/workflows/ci.yml.

set -euo pipefail

root="$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)"
cd "$root"

bin="$root/walrus"
if [[ ! -x "$bin" ]]; then
  echo "walrus не собран: сначала go build -trimpath -o walrus ./cmd/walrus" >&2
  exit 1
fi

# Все сценарии, которые сейчас реально лежат в scenarios/. Сортировка по id
# делает вывод предсказуемым, но не влияет на корректность. E2E_IDS позволяет
# прогнать только выбранные id при локальной отладке.
ids="${E2E_IDS:-$(grep -h '^id:' scenarios/*.yaml | sed 's/^id:[[:space:]]*//' | sort -n)}"
if [[ -z "$ids" ]]; then
  echo "в scenarios/ не найдено ни одного сценария" >&2
  exit 1
fi

# Тайминг-зависимые сценарии прогоняем несколько раз подряд.
repeat_ids="${E2E_REPEAT_IDS:-67}"
repeat_count="${E2E_REPEAT_COUNT:-5}"
if ! [[ "$repeat_count" =~ ^[1-9][0-9]*$ ]]; then
  echo "E2E_REPEAT_COUNT должен быть положительным числом, получено: $repeat_count" >&2
  exit 1
fi

tmpdir="$(mktemp -d)"
trap 'rm -rf "$tmpdir"' EXIT

# timeout есть в Linux-раннерах; на macOS без coreutils просто запускаем без
# внешнего лимита (у детекторов и resolve свои таймауты).
run_limited() {
  local seconds="$1"
  shift
  if command -v timeout >/dev/null 2>&1; then
    timeout "$seconds" "$@"
  elif command -v gtimeout >/dev/null 2>&1; then
    gtimeout "$seconds" "$@"
  else
    "$@"
  fi
}

cluster_healthy() {
  docker exec walrus-pg1 patronictl list -f json 2>/dev/null |
    python3 -c '
import json, sys

members = json.load(sys.stdin)
if len(members) != 3:
    raise SystemExit(1)
roles = [m.get("Role") for m in members]
if roles.count("Leader") != 1 or roles.count("Replica") != 2:
    raise SystemExit(1)
for member in members:
    state = member.get("State")
    if member.get("Role") == "Leader" and state != "running":
        raise SystemExit(1)
    if member.get("Role") == "Replica" and state != "streaming":
        raise SystemExit(1)
' 2>/dev/null
}

wait_cluster_healthy() {
  local deadline=$((SECONDS + ${1:-300}))
  until cluster_healthy; do
    if (( SECONDS >= deadline )); then
      echo "кластер не вернулся в healthy за ${1:-300}s" >&2
      docker exec walrus-pg1 patronictl list || true
      return 1
    fi
    sleep 5
  done
}

group_start() {
  if [[ "${GITHUB_ACTIONS:-}" == "true" ]]; then
    echo "::group::$*"
  else
    echo "=== $* ==="
  fi
}

group_end() {
  if [[ "${GITHUB_ACTIONS:-}" == "true" ]]; then
    echo "::endgroup::"
  fi
}

for id in $ids; do
  reps=1
  if [[ " $repeat_ids " == *" $id "* ]]; then
    reps="$repeat_count"
  fi

  for ((rep = 1; rep <= reps; rep++)); do
    log="$tmpdir/scenario-$id-$rep.log"
    state_db="$tmpdir/state-$id-$rep.db"
    label="scenario id=$id"
    if (( reps > 1 )); then
      label="$label (повтор $rep/$reps)"
    fi

    group_start "$label"

    # tee отключает TTY-режим прогресса (stdout — pipe), поэтому в CI-логе
    # остаются только обычные строки, без escape-последовательностей.
    if ! { printf 'giveup\n' | run_limited 300 "$bin" run "$id" --state-db "$state_db" 2>&1 | tee "$log"; }; then
      echo "::error::$label: walrus run завершился с ненулевым кодом" >&2
      exit 1
    fi

    if ! grep -q 'обнаружена проблема' "$log"; then
      echo "::error::$label: detect не сработал (нет строки 'обнаружена проблема')" >&2
      exit 1
    fi

    if ! grep -q 'закрыта как gave_up' "$log"; then
      echo "::error::$label: в выводе нет подтверждения gave_up" >&2
      exit 1
    fi

    # Существующий механизм ожидания — healthcheck-и compose. После сценария
    # они же проверяют, что стенд не остался в промежуточном состоянии.
    docker compose up -d --wait --wait-timeout 300
    wait_cluster_healthy 300

    group_end
  done
done

echo "e2e пройден для сценариев: $(echo "$ids" | tr '\n' ' ')"
