#!/bin/sh
# Run the differential suites against disposable PostgreSQL and MySQL servers.
set -eu
pg=
my=
cleanup() {
    if [ -n "$pg" ]; then docker rm -fv "$pg" >/dev/null; fi
    if [ -n "$my" ]; then docker rm -fv "$my" >/dev/null; fi
}
trap cleanup EXIT
trap 'exit 1' HUP INT TERM
pg=$(docker run -d --rm -e POSTGRES_PASSWORD=test -e POSTGRES_DB=sieve -p 127.0.0.1::5432 postgres:18.7@sha256:64c8b0d31e4ab6ea665e8426ea406a94bf52de3c05b3a4a8bf713704eefa9328)
my=$(docker run -d --rm -e MYSQL_ROOT_PASSWORD=test -e MYSQL_ROOT_HOST=% -e MYSQL_DATABASE=sieve -p 127.0.0.1::3306 mysql:8.4.13@sha256:2eefa37102820b382a2655dd5f0d3c237dc9e7101881cf8606f0552b134676ac)
pg_host=$(docker port "$pg" 5432/tcp)
my_host=$(docker port "$my" 3306/tcp)
attempts=180
until docker exec "$pg" pg_isready -h 127.0.0.1 -U postgres -d sieve >/dev/null 2>&1 &&
    docker exec "$my" mysql -h 127.0.0.1 -uroot -ptest sieve -e 'SELECT 1' >/dev/null 2>&1; do
    attempts=$((attempts-1))
    if [ "$attempts" -eq 0 ]; then docker logs "$pg"; docker logs "$my"; exit 1; fi
    sleep 1
done
export POSTGRES_DSN="postgres://postgres:test@$pg_host/sieve?sslmode=disable"
export MYSQL_DSN="root:test@tcp($my_host)/sieve?parseTime=true&loc=UTC"
export MYSQL_INTERPOLATE_DSN="$MYSQL_DSN&interpolateParams=true"
cd "$(dirname "$0")/../integration"
GOWORK=off "${GO:-go}" test -race -count=1 -tags=integration -v "$@" ./...
