#!/bin/bash
#запуск PgBouncer в контейнере (без systemd).
#1. подставляем в шаблон адрес upstream/порт из окружения (envsubst)
#2. готовим каталоги логов/runtime/unix-socket
#3. отдаём процесс pgbouncer под uid postgres, чтобы не работать от root
set -euo pipefail

export WALRUS_PGBOUNCER_UPSTREAM_HOST="${WALRUS_PGBOUNCER_UPSTREAM_HOST:-walrus-haproxy}"
export WALRUS_PGBOUNCER_UPSTREAM_PORT="${WALRUS_PGBOUNCER_UPSTREAM_PORT:-5000}"
export WALRUS_PGBOUNCER_PORT="${WALRUS_PGBOUNCER_PORT:-6432}"

CONF_DIR="${WALRUS_PGBOUNCER_CONFIG_DIR:-/etc/pgbouncer}"
CONF="${CONF_DIR}/pgbouncer.ini"
TMPL="${CONF}.tmpl"
LOG_DIR="${WALRUS_PGBOUNCER_LOG_DIR:-/var/log/pgbouncer}"
RUN_DIR="${WALRUS_PGBOUNCER_RUN_DIR:-/var/run/pgbouncer}"
SOCKET_DIR="${WALRUS_PGBOUNCER_SOCKET_DIR:-/var/run/postgresql}"
BIN="${WALRUS_PGBOUNCER_BIN:-/usr/sbin/pgbouncer}"

log() { printf '[walrus/pgbouncer] %s\n' "$*" >&2; }

[ -r "${TMPL}" ] || { log "нет шаблона ${TMPL} - образ собран неверно"; exit 78; }

install -d -o postgres -g postgres -m 0755 "${LOG_DIR}" "${RUN_DIR}" "${SOCKET_DIR}"

envsubst '${WALRUS_PGBOUNCER_UPSTREAM_HOST} ${WALRUS_PGBOUNCER_UPSTREAM_PORT} ${WALRUS_PGBOUNCER_PORT}' \
    < "${TMPL}" > "${CONF}.tmp"
mv "${CONF}.tmp" "${CONF}"
chown postgres:postgres "${CONF}"
chmod 0640 "${CONF}"

log "listen=:${WALRUS_PGBOUNCER_PORT} upstream=${WALRUS_PGBOUNCER_UPSTREAM_HOST}:${WALRUS_PGBOUNCER_UPSTREAM_PORT}"
log "старт ${BIN} ${CONF}"

if [ "$(id -u)" = "0" ]; then
    exec gosu postgres "${BIN}" "${CONF}"
fi
exec "${BIN}" "${CONF}"
