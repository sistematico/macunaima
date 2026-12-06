#!/usr/bin/env bash
set -euo pipefail

url=https://bots.paxa.dev/macunaima/
headers=$(mktemp)
trap 'rm -f -- "$headers"' EXIT

for attempt in 1 2 3 4 5 6; do
  if status=$(curl -q --silent --show-error --max-time 8 \
    --dump-header "$headers" --output /dev/null --write-out '%{http_code}' "$url"); then
    if [[ $status == 401 ]] && grep -Eiq '^WWW-Authenticate: Basic realm="Macunaima"' "$headers"; then
      printf 'Painel público disponível em %s (HTTP %s).\n' "$url" "$status"
      exit 0
    fi
    if [[ $status == 3[0-9][0-9] ]] &&
      grep -iqxF "Location: $url" < <(tr -d '\r' < "$headers"); then
      printf 'A URL %s redireciona para ela mesma (HTTP %s). Confira o modo SSL/TLS e as regras de redirecionamento no Cloudflare.\n' "$url" "$status" >&2
      exit 1
    fi
  else
    status=000
  fi
  if [[ $attempt != 6 ]]; then
    sleep 5
  fi
done

printf 'O endereço público retornou HTTP %s sem confirmar a autenticação do painel.\n' "$status" >&2
exit 1
