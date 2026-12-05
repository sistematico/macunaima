# Macunaíma — Bot Anti-Spam para Telegram

![Macunaíma](./assets/macunaima.jpg)

Macunaíma é um projeto de bot de moderação para grupos do Telegram. O objetivo é usar o Google Gemini para detectar spam em mensagens e links e remover automaticamente o conteúdo identificado.

No branch `main`, o processo Go valida `BOT_TOKEN` com o Telegram na inicialização e fica em execução até receber um sinal de parada. A moderação de mensagens ainda está pendente. A implementação original em TypeScript está no branch `ts`.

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

## CI e deploy na VPS

O [workflow do GitHub Actions](.github/workflows/ci-deploy.yml) roda `go test ./...` e gera um binário Linux em pull requests para `main` e em pushes para `main`. Ele usa a versão estável do Go e reaproveita o cache do Go entre execuções. Após um push com testes e compilação bem-sucedidos, o runner envia o binário por SSH, verifica o SHA-256, substitui o executável de forma atômica e reinicia `macunaima.service`. Se a nova versão falhar ao iniciar, o workflow restaura o executável anterior, quando disponível, e registra a falha no GitHub. [Documentação do GitHub Actions para Go](https://docs.github.com/en/actions/tutorials/build-and-test-code/go)

### Configurar o GitHub

Em **Settings → Secrets and variables → Actions → Secrets**, use os seguintes segredos do repositório.

| Secret | Valor |
| --- | --- |
| `SSH_HOST` | Hostname ou IP da VPS |
| `SSH_USER` | Usuário de deploy na VPS, por exemplo `deploy` |
| `SSH_PASS` | Senha do usuário SSH |
| `SSH_PORT` | Porta SSH, por exemplo `22` |
| `PROJECT_PATH` | Diretório de instalação na VPS, `/opt/bots/macunaima` |

Na aba **Variables**, cadastre `SSH_KNOWN_HOSTS` com a chave pública do servidor. Obtenha a linha pela console da VPS ou por uma sessão SSH já verificada. O alias `macunaima-vps` corresponde ao usado no workflow e é o mesmo em qualquer porta.

```bash
sudo awk '{print "macunaima-vps " $1 " " $2}' /etc/ssh/ssh_host_ed25519_key.pub
```

O binário usa `amd64` por padrão. Confira a VPS com `uname -m`. Para `aarch64`, adicione a variável de repositório `VPS_GOARCH` com o valor `arm64`.

### Preparar a VPS

A VPS precisa ter Linux com systemd, Bash, OpenSSH acessível aos runners do GitHub e autenticação SSH por senha para `SSH_USER`. O exemplo usa o usuário SSH existente `deploy` e um usuário de serviço dedicado chamado `macunaima`. Use o valor de `PROJECT_PATH` em todos os caminhos do executável e do diretório de trabalho.

```bash
sudo useradd --system --no-create-home --shell /usr/sbin/nologin macunaima
sudo install -d -m 0755 -o deploy /opt/bots/macunaima
sudo touch /etc/macunaima.env
sudo chown root:root /etc/macunaima.env
sudo chmod 0600 /etc/macunaima.env
sudoedit /etc/macunaima.env
```

Defina o token no arquivo `/etc/macunaima.env`. A chave do Gemini pode ser configurada no mesmo arquivo quando a moderação estiver implementada.

```dotenv
BOT_TOKEN=seu_token_do_telegram
```

Salve a unit abaixo em `/etc/systemd/system/macunaima.service`, com propriedade de `root`. Com `Type=notify`, o systemd considera o serviço iniciado depois que o programa confirma sua identidade com o Telegram e sinaliza que está pronto. [Manual do systemd](https://www.freedesktop.org/software/systemd/man/latest/systemd.service.html)

```ini
[Unit]
Description=Macunaíma, bot anti-spam para Telegram
Wants=network-online.target
After=network-online.target

[Service]
Type=notify
NotifyAccess=main
User=macunaima
WorkingDirectory=/opt/bots/macunaima
EnvironmentFile=/etc/macunaima.env
ExecStart=/opt/bots/macunaima/macunaima
TimeoutStartSec=20s
Restart=on-failure
RestartSec=5s
NoNewPrivileges=yes

[Install]
WantedBy=multi-user.target
```

Abra `sudo visudo -f /etc/sudoers.d/macunaima-deploy` e conceda ao usuário SSH permissão para reiniciar somente essa unit. Substitua `deploy` pelo valor de `SSH_USER`.

```sudoers
deploy ALL=(root) NOPASSWD: /usr/bin/systemctl restart macunaima.service
```

Carregue a unit e habilite o serviço para o boot. O primeiro push para `main` publica o binário e inicia o serviço.

```bash
sudo systemctl daemon-reload
sudo systemctl enable macunaima.service
```

### Verificar o deploy

Abra a aba **Actions** para acompanhar a execução. Na VPS, consulte o estado do serviço e os logs de inicialização.

```bash
systemctl status macunaima.service
sudo journalctl -u macunaima.service -n 50 --no-pager
```

Se o primeiro deploy falhar ao iniciar, consulte o journal, corrija a configuração da VPS e reexecute o workflow pela aba **Actions**. Para alterar o token, atualize `/etc/macunaima.env` e reinicie o serviço com `sudo systemctl restart macunaima.service`.
