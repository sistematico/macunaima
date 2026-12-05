# Macunaíma — Bot Anti-Spam para Telegram

![Macunaíma](./assets/macunaima.jpg)

Macunaíma é um projeto de bot de moderação para grupos do Telegram. O objetivo é usar o Google Gemini para detectar spam em mensagens e links e remover automaticamente o conteúdo identificado.

O processo Go valida `BOT_TOKEN` com o Telegram na inicialização e pode servir o painel administrativo no mesmo binário. A moderação de mensagens ainda está pendente. A implementação original em TypeScript está no branch `ts`.

## Painel com Podman

O painel usa Go 1.25, PostgreSQL e HTMX 4.0.2. Ele verifica se o bot é administrador ao cadastrar um grupo, permite buscar grupos por nome ou ID e mantém preferências e histórico de alterações por grupo. Detecção de spam, análise de links, captcha e limite de avisos ficam salvos como preferências enquanto o motor de moderação está em desenvolvimento. [HTMX 4.0.2](https://github.com/bigskysoftware/htmx/releases/tag/v4.0.2)

1. Instale o Make, o Podman e um provedor do Compose, como `podman-compose`. Se o projeto ainda estiver sem um arquivo `.env`, use `.env.example` como ponto de partida. [Documentação do Podman Compose](https://docs.podman.io/en/latest/markdown/podman-compose.1.html)
2. Preencha `BOT_TOKEN` e defina senhas diferentes para `DASHBOARD_PASSWORD` e `POSTGRES_PASSWORD`. O nome de usuário do painel usa `admin` por padrão.
3. Inicie o bot e o banco com `make local-up` e abra [http://127.0.0.1:8080](http://127.0.0.1:8080).
4. No Telegram, adicione o bot ao grupo e promova-o a administrador. No painel, cadastre o ID numérico do grupo, incluindo o sinal de menos. O ID aparece em `chat.id` nas atualizações do Telegram, por exemplo em `my_chat_member.chat.id` quando o bot é promovido. [Telegram Bot API](https://core.telegram.org/bots/api#getupdates)

O PostgreSQL roda na rede interna do Compose. Use `make local-status` para conferir os contêineres, `make local-logs` para acompanhar os logs e `make local-down` para encerrar o ambiente. O volume `postgres-data` preserva os dados. Use `make help` para listar os comandos e `make test` para executar os testes Go.

Se você precisar descobrir o ID, rode o trecho abaixo no Bash logo após promover o bot. Ele solicita o token sem exibi-lo e lista o ID e o nome dos grupos nas atualizações de entrada ou promoção. Use-o com bots que recebem atualizações via `getUpdates`. [Telegram Bot API](https://core.telegram.org/bots/api#getupdates)

```bash
read -rs -p 'Token do bot: ' macunaima_token
printf '\n'
printf 'url = "https://api.telegram.org/bot%s/getUpdates"\n' "$macunaima_token" |
  curl -fsS --config - |
  jq -r '.result[] | .my_chat_member.chat? // empty | select(.type == "group" or .type == "supergroup") | [.id, .title] | @tsv'
unset macunaima_token
```

### Usar um PostgreSQL existente

Ao executar `go run .` ou o binário da VPS, exporte `DASHBOARD_ADDR=127.0.0.1:8080`, `DATABASE_URL` e `DASHBOARD_PASSWORD` junto de `BOT_TOKEN`. O usuário do banco precisa poder criar as tabelas na primeira inicialização. Se `DASHBOARD_ADDR` estiver vazia, o processo inicia em modo bot.

Em uma instalação atrás de proxy, use `DASHBOARD_BASE_PATH` para servir o painel sob um prefixo como `/macunaima`.

## Escopo da versão em Go

- Detectar e remover mensagens de spam, com isenção para administradores do grupo.
- Registrar avisos por usuário e aplicar a punição configurada quando o limite for atingido.
- Verificar novos membros com um captcha de boas-vindas.
- Permitir configurações e registros de moderação por grupo.

## Preparar o ambiente

- Instale o [Go](https://go.dev/dl/) 1.25 ou mais recente.
- No Telegram, fale com [@BotFather](https://t.me/BotFather), use `/newbot` e guarde o token do bot.
- Gere uma chave de API no [Google AI Studio](https://aistudio.google.com/apikey).
- Ao adicionar o bot ao grupo, promova-o a administrador com permissões para apagar mensagens e restringir membros.

Guarde o token do Telegram e a chave do Google Gemini fora do controle de versão.

## Deploy na VPS

Com Make, Go 1.25 ou mais recente, Ansible, SSH e curl instalados na máquina que vai publicar, rode:

```sh
make vps-deploy
```

O comando compila o binário Linux em `dist/macunaima`, roda o [playbook](deploy/vps.yml) na VPS Debian `ate` e publica a versão pelo usuário de serviço `deploy`. O playbook configura Caddy e PostgreSQL no Podman e instala a unit do bot caso ela ainda não exista. A publicação verifica o SHA-256, reinicia o serviço e restaura o executável anterior se a verificação local falhar. Por fim, o Make confirma a resposta de autenticação em [https://bots.paxa.dev/macunaima/](https://bots.paxa.dev/macunaima/).

O [inventário padrão](deploy/inventory.example.yml) usa `root@ate` na porta `2200`. O alias precisa resolver na máquina que executa o Ansible e a chave SSH da VPS precisa estar em `known_hosts`. Para usar outro arquivo de inventário, rode `make vps-deploy VPS_INVENTORY=caminho/do/inventario.yml`. O binário usa `amd64` por padrão. Se a VPS usar `aarch64`, passe `VPS_GOARCH=arm64`. Se o seu inventário usa um usuário com senha de sudo, passe `ANSIBLE_ARGS=-K`.

O playbook usa o `BOT_TOKEN` de `/etc/macunaima.env` quando esse arquivo já existe. Na primeira instalação, se o arquivo estiver ausente, forneça o token pelo ambiente do Ansible. O exemplo abaixo lê o token sem exibi-lo no terminal. Rode no Bash.

```bash
read -rs -p 'Token do bot: ' macunaima_token
printf '\n'
MACUNAIMA_BOT_TOKEN="$macunaima_token" make vps-deploy
unset macunaima_token
```

O DNS de `bots.paxa.dev` deve apontar para a origem `ate`. Libere as portas 80 e 443 para o Caddy emitir o certificado. Com o proxy do Cloudflare, use **Full (strict)** após a emissão do certificado na origem. Entre no painel com o usuário `admin` e consulte a senha por uma sessão SSH administrativa com `ssh root@ate cat /etc/macunaima/dashboard.env`.

| Comando | Ação |
| --- | --- |
| `make vps-build` | Compila o binário Linux localmente. |
| `make vps-provision` | Aplica apenas a configuração da VPS com Ansible. |
| `make vps-deploy` | Compila, provisiona, publica e verifica o acesso HTTPS. |
| `make vps-check` | Verifica apenas o acesso HTTPS. |

### Deploy automático pelo GitHub Actions

O [workflow](.github/workflows/ci-deploy.yml) roda os testes e valida o playbook em pull requests para `main`. Em pushes para `main` e execuções manuais nessa branch, ele compila o binário, publica via SSH com o mesmo procedimento de verificação e rollback e checa a URL pública. Antes do primeiro deploy pelo Actions, execute `make vps-provision` para preparar a VPS. [Documentação do GitHub Actions para Go](https://docs.github.com/en/actions/tutorials/build-and-test-code/go)

### Configurar o GitHub

Em **Settings → Secrets and variables → Actions → Secrets**, use os seguintes segredos do repositório.

| Secret | Valor |
| --- | --- |
| `SSH_HOST` | IP público da VPS `ate`, `104.129.28.120` |
| `SSH_USER` | `deploy` |
| `SSH_PASS` | Senha do usuário SSH |
| `SSH_PORT` | `2200` |
| `PROJECT_PATH` | Diretório de instalação na VPS, `/opt/bots/macunaima` |

Na aba **Variables**, cadastre `SSH_KNOWN_HOSTS` com a chave pública do servidor. Obtenha a linha pela console da VPS ou por uma sessão SSH já verificada. O alias `macunaima-vps` corresponde ao usado no workflow e é o mesmo em qualquer porta.

```bash
sudo awk '{print "macunaima-vps " $1 " " $2}' /etc/ssh/ssh_host_ed25519_key.pub
```

O binário usa `amd64` por padrão. Confira a VPS com `uname -m`. Para `aarch64`, adicione a variável de repositório `VPS_GOARCH` com o valor `arm64`.

O usuário `deploy` precisa conseguir autenticar por senha para a publicação pelo GitHub Actions. Use em `SSH_PASS` a senha configurada para essa conta na VPS. O playbook dá a `deploy` a permissão de reiniciar apenas `macunaima.service`.

### Verificar o deploy

Use `make vps-check` para conferir o HTTPS, ou acompanhe a publicação automática na aba **Actions**. Na VPS, consulte o estado e os logs de inicialização do bot.

```bash
systemctl status macunaima.service
sudo journalctl -u macunaima.service -n 50 --no-pager
```

Se o primeiro deploy falhar ao iniciar, consulte o journal, corrija a configuração da VPS e reexecute o workflow pela aba **Actions**. Para alterar o token, atualize `/etc/macunaima.env` e reinicie o serviço com `sudo systemctl restart macunaima.service`.
