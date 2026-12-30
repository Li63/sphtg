#!/bin/bash
set -e

echo "==> Waiting for MySQL (mysql:3306) ..."
until timeout 2 bash -c "echo > /dev/tcp/mysql/3306" 2>/dev/null; do
  sleep 2
done
echo "==> MySQL ready."

echo "==> Waiting for Redis (redis:6379) ..."
until timeout 2 bash -c "echo > /dev/tcp/redis/6379" 2>/dev/null; do
  sleep 2
done
echo "==> Redis ready."

echo "==> Starting geo-server ..."
exec ./geo-server --config configs/config.yaml
