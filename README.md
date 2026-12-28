# Macunaíma — Bot Anti-Spam para Telegram

![Macunaíma](./assets/macunaima.jpg)

Macunaíma é um bot de moderação para grupos do Telegram. Ele detecta spam com o Google Gemini e analisa fotos e vídeos localmente para identificar nudez. Cada grupo controla os filtros, as punições e o canal de logs pelo painel.

O processo Go valida `BOT_TOKEN` na inicialização e recebe mensagens novas e editadas, mudanças de membros e respostas aos botões via `getUpdates`. O mesmo binário também serve o painel administrativo. A implementação original em TypeScript está no branch `ts`.

O código, os testes e os recursos incorporados ao binário ficam em `cmd/macunaima`. Os scripts e playbooks da VPS ficam em `deploy`.

## Índice

- [Painel com Podman](#painel-com-podman)
  - [Usar um PostgreSQL existente](#usar-um-postgresql-existente)
  - [Analisar mídias acima de 20 MB na VPS](#analisar-mídias-acima-de-20-mb-na-vps)
- [Comandos no Telegram](#comandos-no-telegram)
  - [Comandos para o BotFather](#comandos-para-o-botfather)
  - [Configuração no privado](#configuração-no-privado)
  - [Permissões e comportamento no grupo](#permissões-e-comportamento-no-grupo)
  - [Regras do grupo](#regras-do-grupo)
  - [Agenda regional](#agenda-regional)
- [Moderação e auditoria](#moderação-e-auditoria)
- [Preparar o ambiente](#preparar-o-ambiente)
- [Deploy na VPS](#deploy-na-vps)
  - [Deploy automático pelo GitHub Actions](#deploy-automático-pelo-github-actions)
  - [Configurar o GitHub](#configurar-o-github)
  - [Verificar o deploy](#verificar-o-deploy)

## Painel com Podman

O painel usa Go 1.25, PostgreSQL e HTMX 4.0.2. Ele permite buscar grupos por nome ou ID e configurar os filtros. Nas preferências de cada grupo, abra **Logs do grupo** para consultar seu histórico de auditoria. No menu do painel, **Logs globais** reúne os eventos de todos os grupos e identifica a origem de cada registro. As duas páginas exibem 20 eventos por vez. O bot aplica as preferências salvas às próximas mensagens e usa o PostgreSQL para manter o histórico e a fila de entrega dos logs. [HTMX 4.0.2](https://github.com/bigskysoftware/htmx/releases/tag/v4.0.2)

O canal de logs do Telegram, **Logs do grupo** e **Logs globais** exibem o nome, o @usuário (quando disponível), o ID do autor e a mensagem original em novas remoções, avisos, silenciamentos e banimentos motivados por mensagens. O registro inclui o texto, a legenda ou a pergunta da enquete. Mídias sem legenda aparecem pelo tipo, sem anexo. Quem tem acesso ao canal ou aos logs globais também pode ler mensagens apagadas.

1. Instale o Make, o Podman e um provedor do Compose, como `podman-compose`. Se o projeto ainda estiver sem um arquivo `.env`, use `.env.example` como ponto de partida. [Documentação do Podman Compose](https://docs.podman.io/en/latest/markdown/podman-compose.1.html)
2. Preencha `BOT_TOKEN` e defina senhas diferentes para `DASHBOARD_PASSWORD` e `POSTGRES_PASSWORD`. Para ativar o anti-spam, preencha também `GEMINI_API_KEY` com uma chave do Google AI Studio. O nome de usuário do painel usa `admin` por padrão.
3. Inicie o bot e o banco com `make local-up` e abra [http://127.0.0.1:8080](http://127.0.0.1:8080).
4. Adicione o bot ao grupo como administrador com permissão de apagar mensagens. No painel, cadastre o nome de usuário público do supergrupo (como `@meugrupo`) ou informe o ID numérico do grupo, incluindo o sinal de menos. O painel usa o Telegram para converter o nome de usuário no ID.
5. Adicione o bot como administrador do canal de logs do Telegram e habilite a permissão **Publicar mensagens**. O canal padrão é `-1003828517680` e vale para grupos sem canal próprio. Para usar outro canal, preencha **ID do canal de logs** nas preferências do grupo. O painel valida o tipo do chat e as permissões do bot ao configurar um canal próprio. Para voltar ao padrão, limpe o campo e salve.

Em **Grupos descobertos**, o painel mostra grupos e supergrupos ainda sem cadastro. O bot registra mensagens recebidas e mudanças na própria participação para identificar o grupo e a última atividade, sem guardar o conteúdo das mensagens para essa lista. Ele também verifica em segundo plano os IDs conhecidos pela sincronização de banimentos. A Bot API não fornece uma lista completa de grupos. Grupos antigos sem histórico podem aparecer só quando o bot receber uma atualização.

Use **Cadastrar** quando o bot for administrador ou **Sair do grupo** e confirme para removê-lo. A descoberta não ativa os filtros locais. Banimentos globais continuam valendo nos supergrupos onde o bot pode banir usuários.

Em **Grupos**, abra as preferências de um grupo e ative **Boas-vindas**. Selecione um trecho para aplicar negrito, itálico, tachado, código ou inserir um link HTTP(S). Use `{nome}` para mencionar o novo membro pelo nome, `{usuario}` para mostrar o @usuário (ou o nome, se não houver) e `{grupo}` para o nome do grupo. Confira a prévia, que usa dados de exemplo, e salve. Com captcha ativo, o bot aguarda a aprovação do novo membro. A mensagem permanece no grupo por padrão. Para apagá-la automaticamente, escolha de 1 a 2.879 minutos, de 1 a 47 horas ou 1 dia. O [Telegram](https://core.telegram.org/bots/api#deletemessage) exige que a mensagem tenha menos de 48 horas no momento da remoção. Os agendamentos persistem após reinícios e mudanças de prazo só afetam novos envios.

O PostgreSQL roda na rede interna do Compose. Use `make local-status` para conferir os contêineres, `make local-logs` para acompanhar os logs e `make local-down` para encerrar o ambiente. O volume `postgres-data` preserva os dados. Use `make help` para listar os comandos e `make test` para executar os testes Go.

Para descobrir os IDs, pare temporariamente a instância do bot que usa o token. Rode o trecho abaixo no Bash para habilitar as atualizações de administração, promova o bot no grupo ou no canal e rode o trecho de novo. Ele solicita o token sem exibi-lo e lê os IDs de `my_chat_member.chat` e `channel_post.chat`. Reinicie a instância depois de copiar os IDs. Use uma instância de polling por token e remova um eventual webhook antes de iniciar o bot. [Telegram Bot API](https://core.telegram.org/bots/api#getupdates)

```bash
read -rs -p 'Token do bot: ' macunaima_token
printf '\n'
printf 'url = "https://api.telegram.org/bot%s/getUpdates"\n' "$macunaima_token" |
  curl -fsS --config - --get --data-urlencode 'allowed_updates=["my_chat_member","channel_post"]' |
  jq -r '.result[] | (.my_chat_member.chat // .channel_post.chat // empty) | [.type, .id, .title] | @tsv'
unset macunaima_token
```

### Usar um PostgreSQL existente

Ao executar `go run ./cmd/macunaima` ou o binário fora do contêiner, exporte `BOT_TOKEN` e `DATABASE_URL`. Defina `GEMINI_API_KEY` para o filtro de spam. Para servir o painel, defina também `DASHBOARD_ADDR=127.0.0.1:8080` e `DASHBOARD_PASSWORD`. Com `DATABASE_URL` e sem `DASHBOARD_ADDR`, o serviço modera usando as preferências já salvas. O usuário do banco precisa poder criar e atualizar as tabelas durante a inicialização.

Para habilitar a análise de nudez fora do contêiner, instale `ffmpeg` e `ffprobe` no `PATH`, crie um ambiente virtual com Python 3.10 ou superior e exporte o caminho absoluto do interpretador em `NUDITY_PYTHON`. O padrão é o `python3` disponível no `PATH`.

```sh
python3 -m venv .venv
.venv/bin/python -m pip install -r cmd/macunaima/moderation/requirements.txt
export NUDITY_PYTHON="$PWD/.venv/bin/python"
```

Em uma instalação atrás de proxy, use `DASHBOARD_BASE_PATH` para servir o painel sob um prefixo como `/macunaima`.

### Analisar mídias acima de 20 MB na VPS

Na VPS `ate`, o Macunaíma usa o servidor local do Telegram em `127.0.0.1:8081` para analisar mídias acima de 20 MB. O [guia da Bot API local](deploy/telegram-bot-api/README.md) registra a configuração instalada, a migração, os testes e o procedimento para voltar à API pública.

## Comandos no Telegram

No painel, abra **Ajuda** (`/help`) para consultar os comandos e exemplos. No Telegram, envie uma mensagem nova no grupo cadastrado, mesmo com os filtros desligados. Para direcionar o comando a um bot específico, acrescente o nome de usuário dele, como em `/role@NomeDoBot`. Substitua `NomeDoBot` pelo nome real do bot.

| Quem pode usar | Exemplo | Como usar |
| --- | --- | --- |
| Todos no grupo | `/regras` | Consulte as regras cadastradas para este grupo. |
| Todos no grupo | `/role` | Envie sem argumentos para ver a agenda local dos próximos sete dias. |
| Membros sem cargo de administrador | `/report` ou `/reportar` | Responda à mensagem suspeita para incluí-la na denúncia. |
| Administradores | `/config` | Abra as preferências do grupo em conversa privada. |
| Administradores | `/del` ou `/apagar Evite anúncios` | Responda à mensagem para apagá-la em silêncio ou com aviso. |
| Administradores | `/ban Spam recorrente` | Responda à mensagem do membro para bani-lo do supergrupo. |
| Administradores | `/captcha` ou `/captcha 10` | Consulte o estado ou defina o prazo em minutos. |
| Administradores | `/ping` | Confira se o bot responde e veja o tempo de processamento. |

### Comandos para o BotFather

Envie `/setcommands` ao [@BotFather](https://t.me/BotFather), selecione o Macunaíma e cole o bloco inteiro em uma única mensagem.

```text
regras - Consulte as regras deste grupo
role - Veja a agenda local da semana
report - Denuncie uma mensagem aos administradores
reportar - Denuncie uma mensagem aos administradores
config - Abra as configurações do grupo no privado (admin)
del - Apague a mensagem respondida (admin)
apagar - Apague a mensagem respondida com aviso opcional (admin)
ban - Bana permanentemente o autor da mensagem respondida (admin)
captcha - Consulte ou altere o prazo do captcha em minutos (admin)
ping - Confira o tempo de resposta do bot (admin)
start - Abra a configuração pelo link gerado por /config (privado)
cancelar - Cancele a edição pendente (privado)
```

O menu inclui os nomes alternativos e os comandos privados. Para usar `/start`, abra o link gerado por `/config` no grupo. O botão **Iniciar** envia o identificador necessário.

### Configuração no privado

Depois de enviar `/config` no grupo, toque em **Abrir configurações** e em **Iniciar**. O Telegram envia `/start cfg_<ID do grupo>` automaticamente para abrir o grupo correto. Se o bot solicitar um valor, responda à mensagem dele em até 10 minutos. Envie `/cancelar` no privado para abandonar a edição pendente. As alterações já salvas permanecem.

### Permissões e comportamento no grupo

- **`/config`**. Administradores abrem **⚙️ Abrir configurações** no grupo e tocam em **Iniciar** no privado. O menu permite ajustar anti-spam, links, nudez, depuração de mídias, punições, avisos, avatares, captcha (inclusive perguntas personalizadas) e canal de logs. Cada alteração é salva imediatamente no mesmo cadastro do painel. Para valores digitados, responda à solicitação em até 10 minutos ou use `/cancelar`. Só a última solicitação fica ativa. Para definir um canal próprio pelo bot, você também precisa administrá-lo.
- **`/ban [motivo opcional]`**. Administradores podem responder a uma mensagem para banir permanentemente seu autor. O bot tenta apagar o post mesmo se o banimento falhar. Após confirmar o banimento, tenta apagar o comando. Se houver motivo, registra-o na auditoria e anuncia no grupo quem foi banido e por quê, sem identificar o administrador. O comando exige um supergrupo e permissões para o bot banir usuários e apagar mensagens. Administradores são isentos de banimento. [Banimento na API do Telegram](https://core.telegram.org/bots/api#banchatmember)
- **`/report` ou `/reportar`**. Membros sem cargo de administrador podem avisar os administradores do grupo no privado. Responda à mensagem que deseja denunciar para incluí-la como referência. O bot confirma no grupo quantos administradores receberam o aviso. Para receber denúncias, cada administrador precisa iniciar uma conversa privada com o bot. [Limites de conversas privadas do Telegram](https://core.telegram.org/bots#how-are-bots-different-from-humans)
- **`/del [mensagem opcional]` ou `/apagar [mensagem opcional]`**. Administradores podem responder a uma mensagem para apagá-la. O bot apaga a mensagem alvo e o comando. Sem texto, a remoção é silenciosa. Com texto, o bot publica no grupo um aviso que menciona o autor e repete o texto informado. A remoção, o conteúdo removido e o aviso ficam na auditoria do grupo. O bot precisa de permissão para apagar mensagens. Mensagens de administradores, inclusive anônimos, são isentas.
- **`/captcha [minutos]`**. Administradores consultam o estado do captcha e o prazo atual ou definem um novo prazo para responder, de 1 a 1440 minutos (por exemplo, `/captcha 60`). O valor é o mesmo do painel, vale para os próximos desafios do grupo e fica registrado na auditoria.
- **`/role` (rolê)**. Membros e administradores podem consultar a agenda de hoje, amanhã e próximos dias no horário da cidade do grupo. O bot prioriza o endereço público no formato cidade_UF (por exemplo, `@campo_grande_ms` para Campo Grande/MS). Também procura o município e o estado no nome e na descrição. Em caso de homônimos, inclua a UF. Sem localização clara ou atrações com fonte, o bot avisa no grupo.
- **`/ping`**. Administradores recebem `pong` com o tempo de processamento em milissegundos até o envio da resposta.

### Regras do grupo

Envie `/regras` ou `/regras@NomeDoBot` no grupo para ler as regras atuais. Se o campo estiver vazio, o bot informa que ainda não há regras cadastradas. Cada grupo tem seu próprio texto e as alterações valem imediatamente.

- **No painel**, abra **Grupos → Preferências → Regras do grupo**. Digite o texto ou use **Preencher com regra padrão** como ponto de partida e clique em **Salvar preferências**. Para remover as regras, limpe o campo e salve.
- **No Telegram**, um administrador envia `/config` no grupo, abre o menu privado e escolhe **Regras do grupo → Editar regras**. Responda à solicitação com o texto completo em uma mensagem ou use `/cancelar`. Para excluir o texto, escolha **Remover regras → Confirmar remoção**.

Use até 4.096 caracteres. As regras, as boas-vindas e as mensagens enviadas pelo painel aceitam negrito, itálico, tachado, código e links HTTP(S) em Markdown. Use **Prévia** para conferir o resultado. O seletor de emojis também está disponível nas respostas do captcha, que aparecem em botões de texto simples. As consultas e alterações ficam registradas na auditoria sem reproduzir o texto das regras. O comando publica as orientações do grupo e não altera os filtros automáticos.

### Agenda regional

Em um grupo chamado **Curitiba/PR**, envie `/role` para receber até oito opções em Curitiba, separadas entre hoje, amanhã e próximos dias (janela de sete dias). O comando usa a localização do grupo em que foi enviado.

O bot identifica a cidade localmente com os dados da [API de Localidades do IBGE](https://servicodados.ibge.gov.br/api/v1/localidades/municipios?view=nivelado) em `cmd/macunaima/municipios.tsv`. A busca externa usa a cidade, a UF e as datas, sem enviar o ID ou as mensagens do grupo. A resposta fica em memória por 30 minutos por grupo, cidade e dia local, ou por 10 minutos se alguma fonte falhar.

- **Ticketmaster (opcional)**. Para reservar o Gemini para a moderação, configure `TICKETMASTER_API_KEY` no ambiente do serviço e reinicie o bot. A [Discovery API](https://developer.ticketmaster.com/products-and-docs/apis/discovery-api/v2/) exige uma chave própria. Nesse modo o `/role` usa exclusivamente o catálogo da Ticketmaster, mesmo com os filtros desligados. A cobertura varia por cidade e pode deixar de fora eventos regionais e sessões de cinema. Uma falha gera links de busca e o grupo reutiliza essa resposta por cinco minutos.
- **Sympla (padrão)**. Consulta a listagem pública da cidade, sem chave e sem usar o Gemini, mesmo com os filtros desligados. O bot confere município, UF e data de cada evento e descarta cursos, serviços e temporadas acima de três meses.
- **Portais locais**. Campo Grande/MS e Curitiba/PR já têm portais cadastrados. Para incluir outros, defina `ROLE_SOURCES` no formato `Cidade/UF=https://portal/secao`, com vírgula entre endereços e ponto e vírgula entre cidades. O bot escolhe até três matérias recentes pelo título e as envia ao Gemini em uma única chamada. Só entram eventos com nome e local escritos na matéria. Requer `GEMINI_API_KEY` e ao menos um filtro de spam ou nudez ativo.
- **Cota do Gemini**. O `/role` não usa a Pesquisa Google, que [não está incluída no plano gratuito](https://ai.google.dev/gemini-api/docs/pricing) do Gemini 3.1 Flash-Lite. O PostgreSQL guarda a leitura dos portais por até seis horas no mesmo dia, para todos os grupos da cidade. A agenda gasta no máximo um décimo do orçamento diário (10 de 100 por padrão, com mínimo de 1), sem retentativa após falha. Um HTTP 429 pausa todas as chamadas por pelo menos cinco minutos e as da agenda por pelo menos uma hora.

Se a espera por cota for de até 15 segundos, o bot aguarda uma vez. Para esperas maiores, responde só com a Sympla. Sem atrações, oferece links de pesquisa separados por data. Confira datas e horários nas fontes.

## Moderação e auditoria

- **Spam.** O bot envia o texto ou a legenda ao Gemini 3.1 Flash-Lite e só age sobre um veredito booleano válido. Em caso de HTTP 503 ou falha temporária de conexão (como tempo limite excedido), tenta analisar a mesma mensagem mais uma vez se houver orçamento e a espera exigida pelo intervalo entre chamadas ou pelo cabeçalho `Retry-After` for de até 15 segundos. Se a análise ainda falhar, o bot registra a falha. Com **Análise de links** ativada, inclui os endereços visíveis e os destinos ocultos em links do Telegram. O bot analisa os endereços como texto, sem navegar nos sites. Com a opção desligada, retira da análise as URLs identificadas. [Saídas estruturadas do Gemini](https://ai.google.dev/gemini-api/docs/structured-output)
- **Spam fragmentado ou disfarçado.** O bot reúne por até 2 minutos as mensagens de cada autor em cada grupo e analisa o conjunto. Textos de até 30 caracteres sem link esperam cerca de 8 segundos pela continuação, para que a sequência use uma só requisição. Se houver spam, o bot apaga as mensagens da sequência e soma um único aviso. Quando o intervalo ou o orçamento do Gemini impede a análise, ela fica pendente e é tentada de novo enquanto as mensagens estiverem nessa janela. As sequências ficam em memória e se perdem ao reiniciar. Antes da análise, o bot remove caracteres invisíveis e converte letras estilizadas. O texto de enquetes, botões e citações de outros chats também é analisado. Texto dentro de imagens, vídeos ou áudios não é lido.
- **Avatares de novos membros.** Em **Auditoria e novos membros → Avatares por dia**, defina de 1 a 100 análises por grupo ou 0 para desligar (padrão). Requer `GEMINI_API_KEY` e o bot como administrador. A cada entrada, o bot consulta a [foto de perfil disponível](https://core.telegram.org/bots/api#getuserprofilephotos) e envia uma versão JPEG ao Gemini. Bots e administradores são isentos. Suspeitas de nudez ou conteúdo sexual explícito aparecem nos logs do grupo com o ID do membro, sem anexar a imagem nem aplicar punições. Não há varredura de membros antigos. O bot guarda os identificadores das fotos tentadas no último dia de uso para evitar repetições no mesmo dia e grupo. Cada tentativa usa a cota global do anti-spam, sem retentativa. A fila em memória comporta 32 entradas e se perde ao reiniciar. Entradas podem ser ignoradas se a fila estiver cheia, a cota estiver indisponível ou a API estiver em pausa.
- **Orçamento do Gemini.** Com os filtros de spam e nudez desligados, o grupo não faz novas requisições ao Gemini. A análise de avatares fica suspensa mesmo com limite diário configurado, e o `/role` usa só a Sympla ou uma leitura de portais já salva. O bot confere os filtros antes de cada tentativa, inclusive para pedidos em fila. O bot reserva até 5 requisições por minuto, espaçadas, e 100 por dia somando todos os grupos. O PostgreSQL preserva o orçamento após reinícios. Ajuste `GEMINI_REQUESTS_PER_MINUTE` e `GEMINI_REQUESTS_PER_DAY` no ambiente do bot conforme as cotas do projeto no AI Studio. O dia reinicia à meia-noite no horário do Pacífico. Sem orçamento, a análise de spam é tentada de novo por até 2 minutos e depois descartada. Uma resposta HTTP 429 suspende novas chamadas ao Gemini por pelo menos cinco minutos e respeita um `Retry-After` maior. A análise de mídia usa o detector local. [Limites da API Gemini](https://ai.google.dev/gemini-api/docs/rate-limits)
- **Nudez.** A API pública do Telegram permite baixar até 20 MB por mídia. Com a API local, o Macunaíma aceita até 1.250 MB e lê o arquivo no cache do Telegram. O FFmpeg prepara uma imagem por foto ou até 24 quadros distribuídos pelo vídeo, com frequência máxima de um quadro por segundo. Em vídeos acima de 20 MB, o FFmpeg busca esses pontos diretamente no arquivo. Para vídeos da API local acima de 20 MB ou com tamanho desconhecido no Telegram, o bot dá até dois minutos para obter o arquivo, 90 segundos para extrair os quadros e 45 segundos para a inferência. As demais mídias têm 45 segundos para a análise inteira. O avmosaic 0.1.2 roda em CPU com o modelo NudeNet 320n e sinaliza classes explícitas a partir de 0,60 de confiança. A análise também aceita vídeos circulares, animações e documentos de mídia em formatos suportados. Os downloads feitos pelo Macunaíma na API pública são removidos ao fim da análise. A amostragem pode perder cenas breves, e a classificação pode ter falsos positivos. [avmosaic](https://pypi.org/project/avmosaic/0.1.2/) · [Limite de download do Telegram](https://core.telegram.org/bots/api#getfile)
- **Punições.** Escolha uma ação por filtro no painel de cada grupo. O bot pode apenas registrar a detecção, apagar a mensagem, apagar e silenciar o autor, ou apagar e bani-lo. Para silêncio ou banimento temporário, escolha minutos, horas, dias ou meses, até 365 dias. Cada mês equivale a 30 dias. Para banir sem prazo, marque **Banimento permanente**. O padrão para grupos existentes é apagar a mensagem. Silêncio e banimento exigem um supergrupo e que o bot possa banir usuários. Ao banir, o Telegram também apaga as mensagens anteriores do autor no supergrupo. [Telegram Bot API](https://core.telegram.org/bots/api#banchatmember)
- **Limite de avisos.** Vale para filtros configurados para silenciar ou banir por prazo. Spam e nudez detectados automaticamente somam avisos na mesma contagem, separada por membro e por grupo. Cada infração apaga a mensagem e soma um aviso. Antes do limite, o bot menciona o autor no grupo com a contagem, a punição prevista e o botão **Remover aviso**. Só administradores do grupo podem usar o botão. Ao atingir o limite (1 a 10, padrão 3), o bot aplica a punição do filtro e zera a contagem. Com limite 1, a punição vem na primeira infração. O banimento permanente pune na hora, sem avisos, e filtros que só apagam a mensagem não somam avisos. A página **Avisos** do painel lista os avisos ativos de todos os grupos e permite remover cada um. Ao remover um aviso, pelo botão ou pelo painel, o bot atualiza a mensagem do aviso no grupo. As remoções ficam na auditoria do grupo. Administradores continuam isentos.
- **Banimentos no painel.** A lista mostra os banimentos ativos aplicados pelo Macunaíma após a atualização, incluindo o comando `/ban`. Eles começam como locais e valem no grupo de origem. Cada banimento pode ser revogado ou alterado para global, que vale nos supergrupos conhecidos onde o bot pode banir usuários. Use **Alterar término** para definir uma nova data e hora em UTC ou tornar o banimento permanente. Tornar um banimento local novamente preserva o banimento no grupo de origem e outras punições vigentes. O painel mostra as mudanças pendentes de sincronização. Após a revogação no Telegram, o usuário pode voltar por conta própria. [Telegram Bot API](https://core.telegram.org/bots/api#unbanchatmember)
- **Debug de mídia.** Com a detecção de nudez ativa, ligue **Debug de mídia** e salve as preferências do grupo. A opção começa desligada. Os administradores que já iniciaram uma conversa privada com o bot recebem o tipo de mídia, o ID da mensagem, a duração e o resultado de cada análise, incluindo falhas. Administradores podem testar com as próprias mídias e continuam isentos de punições.
- **Aplicação das regras.** Se os dois filtros detectarem a mesma mensagem, prevalece o banimento permanente, seguido de banimento temporário, silêncio, remoção e registro. Entre duas punições temporárias do mesmo tipo, vale a mais longa. Se um filtro falhar, o outro ainda pode agir. Administradores e mensagens publicadas em nome de um chat com autoria individual oculta são isentos. Falhas ao verificar o autor preservam a mensagem.
- **Captcha de boas-vindas.** Ative a opção no painel de um supergrupo com canal de logs configurado. O bot precisa ter permissão para banir usuários. Em **Auditoria e novos membros**, escolha entre **Soma automática** (padrão), **Código numérico** (o membro identifica o código exibido), **Mapa de emojis**, **Contagem de emojis**, **Misto** e **Perguntas personalizadas**.

  No **Mapa**, o membro localiza um emoji em uma grade 3 × 3, contando a partir da esquerda ou da direita. Na **Contagem**, escolhe um par na ordem solicitada. Por exemplo, para 🍎 🐸 🍎 🔑 🐸 🍎, o par que aparece duas vezes e uma vez, respectivamente, é 🐸 🔑. O modo **Misto** sorteia um desses dois desafios a cada entrada. Com 6 alternativas, um palpite ao acaso tem 1 chance em 6 de acertar. Os desafios são gerados localmente e podem ser resolvidos por bots que interpretem o texto.

  Em **Editar perguntas e respostas**, cadastre até 10 perguntas por grupo, com respostas corretas e alternativas incorretas, uma por linha. O bot sorteia uma pergunta e uma das respostas corretas, completa o teclado com alternativas incorretas e embaralha a ordem. Cadastre alternativas incorretas suficientes para preencher os demais botões.

  Cada grupo pode definir o prazo para responder (1 a 1440 minutos, ou seja, até 24 horas), o número de alternativas (2 a 6) e a espera para voltar ao grupo após uma resposta errada ou a expiração (1 a 1440 minutos). Os padrões são 5 minutos, 4 alternativas e 1 minuto, respectivamente. Só o destinatário pode responder, e o acerto libera o envio de mensagens. Administradores e bots são isentos. Os desafios pendentes sobrevivem a reinícios e mantêm as regras da publicação, mesmo após edições no painel. Desativar a opção cancela os desafios pendentes. Se o serviço ficar indisponível, o Telegram libera a restrição automaticamente após o dobro do prazo original do desafio. [Permissões de membros na API do Telegram](https://core.telegram.org/bots/api#restrictchatmember)
- **Auditoria.** As ações do bot em grupos cadastrados aparecem em **Logs do grupo**, em **Logs globais** e na fila do canal do grupo. A auditoria inclui comandos e respostas, ações de configuração, mensagens enviadas pelo painel, entrada de membros, boas-vindas, captchas, análises, isenções, avisos, punições, remoções, esperas e falhas. No `/role`, acompanhe pelo número da mensagem o pedido, a localização, o uso do cache, a espera por cota com previsão de retomada em UTC, a nova tentativa, o resultado e o envio. Pedidos agrupados indicam a mensagem da consulta pendente. A entrega da auditoria atualiza o próprio registro para evitar um ciclo de publicações. Os cards usam 🟥 para falhas e rejeições, 🟧 para detecções e medidas de moderação, 🟨 para avisos, denúncias e ações pendentes, 🟩 para aprovações e liberações, 🟪 para configurações e 🟦 para informações gerais. Cada evento identifica o grupo e, quando aplicável, a mensagem. O histórico e o canal recebem metadados, mensagens de erro resumidas e os motivos informados no `/ban`. Ao trocar o canal nas preferências do grupo, registros anteriores sem destino entram na fila.
- **Falhas de publicação.** A fila fica no PostgreSQL e tenta publicar de novo um minuto após cada falha. A entrega posterior registra a falha anterior. Um envio sem confirmação pode ser repetido com o mesmo ID de evento. Eventos já associados a um canal mantêm aquele destino após trocas no painel. Durante falhas ao gravar no banco, o serviço tenta publicar diretamente se já tiver o ID do canal. Falhas gerais sem destino conhecido aparecem no log do processo.

## Preparar o ambiente

- Instale o [Go](https://go.dev/dl/) 1.25 ou mais recente.
- No Telegram, fale com [@BotFather](https://t.me/BotFather), use `/newbot` e guarde o token do bot.
- Gere uma chave de API no [Google AI Studio](https://aistudio.google.com/apikey).
- Ao adicionar o bot ao grupo, promova-o a administrador com permissão para apagar mensagens.

Guarde o token do Telegram e a chave do Google Gemini fora do controle de versão.

## Deploy na VPS

Com Make, Go 1.25 ou mais recente, Ansible, SSH e curl instalados na máquina que vai publicar, rode:

```sh
make vps-deploy
```

O comando compila o binário Linux em `dist/macunaima`, roda o [playbook](deploy/vps.yml) na VPS Debian `ate` e publica a versão pelo usuário de serviço `deploy`. O playbook configura Caddy e PostgreSQL no Podman e instala a unit do bot caso ela ainda não exista. A publicação verifica o SHA-256, reinicia o serviço e restaura o executável anterior se a verificação local falhar. Por fim, o Make confirma a resposta de autenticação em [https://bots.paxa.dev/macunaima/](https://bots.paxa.dev/macunaima/).

O [inventário padrão](deploy/inventory.example.yml) usa `root@ate` na porta `2200`. O alias precisa resolver na máquina que executa o Ansible e a chave SSH da VPS precisa estar em `known_hosts`. Para usar outro arquivo de inventário, rode `make vps-deploy VPS_INVENTORY=caminho/do/inventario.yml`. O binário usa `amd64` por padrão. Se a VPS usar `aarch64`, passe `VPS_GOARCH=arm64`. Se o seu inventário usa um usuário com senha de sudo, passe `ANSIBLE_ARGS=-K`.

O playbook usa o `BOT_TOKEN` de `/etc/macunaima/macunaima.env`. Em instalações existentes, `make vps-provision` migra o arquivo de ambiente e atualiza a unit do systemd. Na primeira instalação, forneça o token pelo ambiente do Ansible. O exemplo abaixo lê o token sem exibi-lo no terminal. Rode no Bash.

```bash
read -rs -p 'Token do bot: ' macunaima_token
printf '\n'
MACUNAIMA_BOT_TOKEN="$macunaima_token" make vps-deploy
unset macunaima_token
```

Para habilitar o filtro de spam na VPS, adicione `GEMINI_API_KEY` ao arquivo privado `/etc/macunaima/macunaima.env` e reinicie `macunaima.service`. O playbook instala o FFmpeg e prepara o ambiente Python do avmosaic em `/opt/macunaima-nudity`. Em instalações existentes, rode `make vps-provision` para instalar essas dependências antes da primeira atualização que usa a análise de mídia.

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
| `SSH_PASS` | Senha do usuário SSH |
| `PROJECT_PATH` | Diretório de instalação na VPS, `/opt/bots/macunaima` |

O workflow conecta à VPS como `deploy` pela porta `2200`.

Na aba **Variables**, cadastre `SSH_KNOWN_HOSTS` com a chave pública do servidor. Obtenha a linha pela console da VPS ou por uma sessão SSH já verificada. O alias `macunaima-vps` corresponde ao usado no workflow e é o mesmo em qualquer porta.

```bash
sudo awk '{print "macunaima-vps " $1 " " $2}' /etc/ssh/ssh_host_ed25519_key.pub
```

O binário usa `amd64` por padrão. Confira a VPS com `uname -m`. Para `aarch64`, adicione a variável de repositório `VPS_GOARCH` com o valor `arm64`.

O usuário `deploy` precisa conseguir autenticar por senha para a publicação pelo GitHub Actions. Use em `SSH_PASS` a senha configurada para essa conta na VPS. O playbook dá a `deploy` a permissão de reiniciar apenas `macunaima.service`.

### Verificar o deploy

Use `make vps-check` para conferir o HTTPS, ou acompanhe a publicação automática na aba **Actions**. Na VPS, consulte o estado e os logs de inicialização do bot.

Se o Cloudflare redirecionar a URL HTTPS para ela mesma, confira se `bots.paxa.dev` usa **Full (strict)** para a conexão com o Caddy. Se a zona tiver outros hosts com requisitos diferentes, aplique o modo **Strict** por uma Configuration Rule limitada a `bots.paxa.dev`. [Diagnóstico de redirecionamentos no Cloudflare](https://developers.cloudflare.com/ssl/troubleshooting/too-many-redirects/)

```bash
systemctl status macunaima.service
sudo journalctl -u macunaima.service -n 50 --no-pager
```

Se o primeiro deploy falhar ao iniciar, consulte o journal, corrija a configuração da VPS e reexecute o workflow pela aba **Actions**. Para alterar o token, atualize `/etc/macunaima/macunaima.env` e reinicie o serviço com `sudo systemctl restart macunaima.service`.
