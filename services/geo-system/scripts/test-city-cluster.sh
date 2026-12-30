#!/usr/bin/env bash
# Use a disposable MySQL database and the other repository's Node test server.
set -euo pipefail
repo="$(cd "$(dirname "$0")/.." && pwd)"
export CLUSTER_TEST_SITE_ROOT="$(cd "${1:?Pass the city platform checkout path}" && pwd)"
test -f "$CLUSTER_TEST_SITE_ROOT/tests/geo-fixture.js"
cd "$repo"
name="geo-city-test-$(openssl rand -hex 6)"
export CLUSTER_TEST_MYSQL_PASSWORD="$(openssl rand -hex 20)"
scripts/dev-runtime.sh exclusive -- docker run -d --rm --name "$name" \
  --tmpfs /var/lib/mysql -p 127.0.0.1:0:3306 \
  -e MYSQL_ROOT_PASSWORD="$(openssl rand -hex 20)" -e MYSQL_DATABASE=geo_cluster_test \
  -e MYSQL_USER=geo_test -e MYSQL_PASSWORD="$CLUSTER_TEST_MYSQL_PASSWORD" \
  mysql:8.4 --innodb-flush-log-at-trx-commit=2 --skip-log-bin
cleanup_city_mysql() {
  cd "$repo"
  scripts/dev-runtime.sh exclusive -- docker stop "$name"
}
trap cleanup_city_mysql EXIT
port="$(docker ps --filter "name=^/${name}$" --format '{{.Ports}}' | sed -nE 's!.*127[.]0[.]0[.]1:([0-9]+)->3306/.*!\1!p')"
[[ "$port" =~ ^[0-9]+$ ]] || { echo 'Missing localhost MySQL port' >&2; exit 1; }
export CLUSTER_TEST_MYSQL_PORT="$port"
for _ in {1..60}; do
  if docker logs "$name" 2>&1 | grep 'ready for connections' | grep 'port: 3306' >/dev/null; then break; fi
  sleep 1
done
cd geo_system/server
go test -count=1 -timeout 3m -v ./internal/domain/automationexec -run '^TestCityClusterIntegration$'
