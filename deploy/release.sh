#!/usr/bin/env bash
set -euo pipefail
if [[ $(hostname -s) != ate ]]; then
  echo 'O host conectado não é a VPS ate. Confira SSH_HOST e SSH_KNOWN_HOSTS.' >&2
  exit 1
fi
directory=$1
checksum=$2
exec 9>"$directory/.macunaima-deploy.lock"
if ! flock -w 120 9; then
  echo 'Outro deploy está em andamento na VPS.' >&2
  exit 1
fi
binary="$directory/macunaima"
staged=$(mktemp "$directory/.macunaima.XXXXXX")
previous="$staged.previous"
cleanup() { rm -f -- "$staged"; }
trap cleanup EXIT

cat > "$staged"
received=$(sha256sum < "$staged")
if [[ ${received%% *} != "$checksum" ]]; then
  echo "SHA-256 do binário recebido diverge do esperado." >&2
  exit 1
fi
chmod 0755 "$staged"
if [[ -f $binary ]]; then
  ln -- "$binary" "$previous"
fi
mv -fT -- "$staged" "$binary"

if sudo -n /usr/bin/systemctl restart macunaima.service &&
   /usr/bin/systemctl is-active --quiet macunaima.service &&
   [[ $(curl -q --noproxy '*' --silent --show-error --max-time 5 \
        --output /dev/null --write-out '%{http_code}' http://127.0.0.1:18080/macunaima/) == 401 ]]; then
  rm -f -- "$previous"
  exit 0
fi

echo "O serviço ou o painel local falhou na verificação. Consulte o journal na VPS." >&2
if [[ -f $previous ]]; then
  mv -fT -- "$previous" "$binary"
  if sudo -n /usr/bin/systemctl restart macunaima.service &&
     /usr/bin/systemctl is-active --quiet macunaima.service; then
    echo "Versão anterior restaurada." >&2
  else
    echo "Binário anterior restaurado, mas o serviço falhou ao reiniciar." >&2
  fi
fi
exit 1
