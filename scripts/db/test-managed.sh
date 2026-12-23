#!/usr/bin/env bash
# Exercises the managed-Postgres bootstrap, migration, and isolation suite
# against a throwaway postgres:17 container with password auth and a
# non-superuser admin role (CREATEROLE CREATEDB only).
set -euo pipefail

if ! command -v docker >/dev/null 2>&1; then
    echo "docker is required for test-managed" >&2
    exit 1
fi

rand_pw() {
    # 48 hex chars (192 bits of entropy) — satisfies >= 32 chars and URL-safe.
    od -An -tx1 -N24 /dev/urandom | tr -d ' \n'
}

su_pw="$(rand_pw)"
admin_pw="$(rand_pw)"
# Include SQL-metacharacters in the initial passwords to exercise format('%L')
# quoting; the second bootstrap rotates them to URL-safe hex passwords.
mig_pw_1="$(rand_pw)'\$;\\"
app_pw_1="$(rand_pw)'\$;\\"
mig_pw_2="$(rand_pw)"
app_pw_2="$(rand_pw)"

container_id=""
cleanup() {
    if [ -n "${container_id}" ]; then
        docker rm -f "${container_id}" >/dev/null 2>&1 || true
    fi
}
trap cleanup EXIT

container_id="$(docker run -d \
    -e "POSTGRES_PASSWORD=${su_pw}" \
    -e "POSTGRES_INITDB_ARGS=--auth-host=scram-sha-256 --auth-local=scram-sha-256" \
    -p 127.0.0.1:0:5432 \
    postgres:17)"

port="$(docker port "${container_id}" 5432/tcp | awk -F: '{print $NF}' | head -n1)"
if [ -z "${port}" ]; then
    echo "failed to resolve mapped port for throwaway postgres container" >&2
    exit 1
fi

# Wait until Postgres finishes initdb, accepts TCP scram-sha-256 connections
# inside the container, and the host loopback port forwarder is accepting TCP.
ready=0
for _ in $(seq 1 60); do
    if docker exec -e "PGPASSWORD=${su_pw}" "${container_id}" \
        psql -h 127.0.0.1 -U postgres -d postgres -c 'SELECT 1' >/dev/null 2>&1 \
        && (exec 3<>"/dev/tcp/127.0.0.1/${port}") >/dev/null 2>&1; then
        ready=1
        break
    fi
    sleep 0.5
done

if [ "${ready}" -ne 1 ]; then
    echo "throwaway postgres:17 container did not become ready" >&2
    docker logs "${container_id}" >&2 || true
    exit 1
fi

# Create a managed-provider-style admin role: CREATEROLE + CREATEDB only.
docker exec -e "PGPASSWORD=${su_pw}" "${container_id}" \
    psql -h 127.0.0.1 -U postgres -d postgres -v ON_ERROR_STOP=1 -q \
    -c "CREATE ROLE faro_admin LOGIN CREATEROLE CREATEDB NOSUPERUSER NOBYPASSRLS NOREPLICATION PASSWORD '${admin_pw}';"

admin_bootstrap_url="postgres://faro_admin:${admin_pw}@127.0.0.1:${port}/postgres?sslmode=disable"

# First bootstrap creates roles, sets initial passwords, and creates database faro.
BOOTSTRAP_DATABASE_URL="${admin_bootstrap_url}" \
APP_MIGRATOR_PASSWORD="${mig_pw_1}" \
APP_USER_PASSWORD="${app_pw_1}" \
    go run ./cmd/dbsetup

# Second bootstrap proves idempotency and rotates passwords.
BOOTSTRAP_DATABASE_URL="${admin_bootstrap_url}" \
APP_MIGRATOR_PASSWORD="${mig_pw_2}" \
APP_USER_PASSWORD="${app_pw_2}" \
    go run ./cmd/dbsetup

mig_url="postgres://app_migrator:${mig_pw_2}@127.0.0.1:${port}/faro?sslmode=disable"
app_url="postgres://app_user:${app_pw_2}@127.0.0.1:${port}/faro?sslmode=disable"
admin_faro_url="postgres://faro_admin:${admin_pw}@127.0.0.1:${port}/faro?sslmode=disable"
su_faro_url="postgres://postgres:${su_pw}@127.0.0.1:${port}/faro?sslmode=disable"

# Apply migrations twice to verify idempotency.
MIGRATION_DATABASE_URL="${mig_url}" go run ./cmd/server migrate
MIGRATION_DATABASE_URL="${mig_url}" go run ./cmd/server migrate

# Run the managed verification suite (including superuser drift tests).
MANAGED_ADMIN_URL="${admin_faro_url}" \
MANAGED_MIGRATION_URL="${mig_url}" \
MANAGED_DATABASE_URL="${app_url}" \
MANAGED_SUPERUSER_URL="${su_faro_url}" \
    go test -race -count=1 -tags managed -run '^TestManaged' ./internal/db
