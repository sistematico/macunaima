# Bot API local do Telegram na VPS `ate`

O serviço `telegram-bot-api.service` roda o servidor oficial do Telegram em modo `--local`, empacotado na imagem `aiogram/telegram-bot-api`. O Podman Quadlet fixa a imagem por digest e publica a porta apenas em `127.0.0.1:8081`. O Macunaíma usa essa API para polling, moderação e painel. As credenciais da aplicação Telegram ficam em arquivo privado, separado do token do bot. [Servidor oficial](https://github.com/tdlib/telegram-bot-api#usage) · [Imagem do aiogram](https://hub.docker.com/r/aiogram/telegram-bot-api)

## Arquivos da VPS

| Caminho na VPS | Cópia local | Dono e modo |
| --- | --- | --- |
| `/etc/containers/systemd/telegram-bot-api.container` | [Cópia integral do Quadlet](telegram-bot-api.container) | `root:root`, `0644` |
| `/etc/macunaima/macunaima.env` | [Cópia com credenciais omitidas](macunaima.env.example) | `root:root`, `0600` |
| `/etc/macunaima/telegram-bot-api.env` | [Cópia com credenciais omitidas](telegram-bot-api.env.example) | `root:root`, `0600` |
| `/tmp/macunaima-telegram-api-help` | [Cópia vazia do arquivo temporário de diagnóstico](tmp/macunaima-telegram-api-help) | `root:root`, `0644` |

A única alteração de configuração em `macunaima.env` foi a inclusão de `TELEGRAM_BOT_API_URL=http://127.0.0.1:8081`. Em uma instalação existente, acrescente essa linha ao arquivo privado e preserve os outros valores. O arquivo `telegram-bot-api.env` guarda o `api_id` e o `api_hash` da aplicação Telegram.

A instalação também criou `/var/lib/telegram-bot-api` com dono `deploy:deploy` e modo `0700`. O diretório contém o estado do Telegram e o cache de mídias, cujos caminhos podem conter o token do bot. O Quadlet o monta no mesmo caminho absoluto dentro e fora do contêiner, de modo que o processo Go possa abrir os caminhos retornados por `getFile`. O repositório guarda a configuração para recriar o serviço. O estado do contêiner, o conteúdo do cache e a unit gerada pelo systemd ficam na VPS.

## Recriar o serviço

Execute na VPS, a partir da raiz de uma cópia deste repositório. A instalação em `ate` usou Debian 13, Podman 5.4.2 e a conta `deploy` com UID e GID `1000:1000`. Em outro host, confira `id deploy` e ajuste `User=` no Quadlet aos IDs da conta que executa o Macunaíma. Os comandos pressupõem o Macunaíma já provisionado e a porta 8081 livre.

```sh
id deploy
sudo ss -ltn '( sport = :8081 )'
sudo install -d -m 0700 -o deploy -g "$(id -gn deploy)" /var/lib/telegram-bot-api
sudo install -d -m 0755 /etc/containers/systemd
sudo install -m 0644 deploy/telegram-bot-api/telegram-bot-api.container \
  /etc/containers/systemd/telegram-bot-api.container
if ! sudo test -e /etc/macunaima/telegram-bot-api.env; then
  sudo install -m 0600 deploy/telegram-bot-api/telegram-bot-api.env.example \
    /etc/macunaima/telegram-bot-api.env
fi
sudoedit /etc/macunaima/telegram-bot-api.env
sudo podman pull "$(sed -n 's/^Image=//p' deploy/telegram-bot-api/telegram-bot-api.container)"
sudo systemctl daemon-reload
sudo systemctl start telegram-bot-api.service
```

Preencha `TELEGRAM_API_ID` e `TELEGRAM_API_HASH` com os valores do portal do Telegram no passo do `sudoedit`. O Quadlet gera `telegram-bot-api.service` e o inclui em `multi-user.target` para a inicialização da VPS. Com `Pull=never`, a imagem precisa estar disponível no armazenamento do Podman de root antes de iniciar. [Credenciais do Telegram](https://core.telegram.org/api/obtaining_api_id) · [Unidades geradas pelo Quadlet](https://docs.podman.io/en/v5.4.2/markdown/podman-systemd.unit.5.html)

```sh
sudo systemctl is-active telegram-bot-api.service
sudo ss -ltn '( sport = :8081 )'
curl -sS --max-time 5 -o /dev/null -w '%{http_code}\n' http://127.0.0.1:8081/
```

A raiz deve responder HTTP 404. Isso confirma que o servidor HTTP está respondendo. A autenticação do bot é conferida depois da migração.

## Migrar da API pública

Pare o polling, encerre a sessão na API pública com `logOut`, acrescente o endpoint local no arquivo de ambiente e inicie o Macunaíma. O Telegram permite entrar na API local imediatamente e bloqueia o retorno à API pública por 10 minutos após o `logOut`. Em uma instalação nova, configure o endpoint antes de iniciar o bot pela primeira vez e use `logOut` se ele já tiver uma sessão na API pública. [Migração para a API local](https://github.com/tdlib/telegram-bot-api#moving-a-bot-to-a-local-server) · [Método `logOut`](https://core.telegram.org/bots/api#logout)

Em uma sessão Bash, use a função abaixo para inserir o token sem eco no terminal. O `curl` recebe a URL pelo stdin para manter o token fora dos argumentos do processo. Execute a função com o rastreamento do shell desligado. O comando exige `curl` e `jq`.

```bash
telegram_logout() {
  local token
  read -rs -p 'Token do bot: ' token
  printf '\n' >&2
  printf 'url = "%s/bot%s/logOut"\n' "$1" "$token" |
    curl --silent --fail --max-time 20 --request POST --config - |
    jq -e '.ok == true and .result == true'
}

sudo systemctl stop macunaima.service
telegram_logout https://api.telegram.org
```

Depois que o comando retornar `true`, use `sudoedit /etc/macunaima/macunaima.env` para adicionar `TELEGRAM_BOT_API_URL=http://127.0.0.1:8081`. Em seguida, execute `sudo systemctl start macunaima.service`. Se o `logOut` falhar, confira a resposta e a conexão antes de prosseguir com a troca de endpoint.

## Verificar a operação

```sh
sudo systemctl is-active telegram-bot-api.service macunaima.service
sudo systemctl show macunaima.service -p MainPID -p SubState -p NRestarts
sudo ss -tnp '( dport = :8081 )'
sudo runuser -u deploy -- test -r /var/lib/telegram-bot-api
sudo du -sh /var/lib/telegram-bot-api
```

Em `ate`, após a migração, os dois serviços ficaram ativos, a chamada `getMe` pela API local confirmou a identidade do bot e o processo do Macunaíma abriu conexão com a porta 8081. Os testes Go passaram. Para verificar o fluxo de mídia em produção, envie um vídeo novo entre 20 MB e 250 MB a um grupo com detecção de nudez e **Debug de mídia** ativos. O bot deve enviar o resultado da análise aos administradores que já iniciaram uma conversa com ele. A verificação da migração não incluiu o reenvio do vídeo original.

Na versão do Macunaíma em execução durante a migração, o limite por mídia era de 250 MB e o prazo para obter e analisar cada mídia era de 45 segundos. O FFmpeg prepara até 24 quadros por vídeo. Acompanhe o espaço com `du -sh` sobre o diretório inteiro para evitar expor nomes de subdiretórios do cache.

## Voltar à API pública

1. Aguarde o fim dos 10 minutos de bloqueio da API pública se a migração acabou de ocorrer.
2. Pare `macunaima.service` e execute `telegram_logout http://127.0.0.1:8081` com a função acima. Confirme que o retorno foi `true`.
3. Remova a linha `TELEGRAM_BOT_API_URL` de `/etc/macunaima/macunaima.env` e inicie `macunaima.service`. Confira que ele volta a ficar ativo. O limite de download volta a ser 20 MB.
4. Se for desativar o servidor local, pare `telegram-bot-api.service` e mova o Quadlet para fora de `/etc/containers/systemd/` antes de executar `sudo systemctl daemon-reload`. Guarde o cache e o arquivo de credenciais sob as permissões originais se pretende voltar a usar o modo local.
