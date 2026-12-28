package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := run(ctx); err != nil && ctx.Err() == nil {
		log.Fatal(err)
	}
}

func run(ctx context.Context) error {
	token := strings.TrimSpace(os.Getenv("BOT_TOKEN"))
	if token == "" {
		return fmt.Errorf("defina a variável de ambiente BOT_TOKEN")
	}
	telegram, err := parseTelegramEndpoint(strings.TrimSpace(os.Getenv("TELEGRAM_BOT_API_URL")))
	if err != nil {
		return err
	}

	client := &http.Client{
		Timeout: 10 * time.Second,
		CheckRedirect: func(_ *http.Request, _ []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
	bot, err := telegram.identity(ctx, client, token)
	if err != nil {
		return err
	}
	log.Printf("Autenticação no Telegram confirmada para @%s", bot.Username)

	addr := strings.TrimSpace(os.Getenv("DASHBOARD_ADDR"))
	dsn := strings.TrimSpace(os.Getenv("DATABASE_URL"))
	if addr != "" && dsn == "" {
		return errors.New("defina DATABASE_URL para habilitar o painel")
	}
	if dsn != "" {
		setup, cancel := context.WithTimeout(ctx, 7*time.Second)
		db, err := pgxpool.New(setup, dsn)
		if err != nil {
			cancel()
			return errors.New("DATABASE_URL inválida")
		}
		defer db.Close()
		_, err = db.Exec(setup, dashboardSchema)
		cancel()
		if err != nil {
			return errors.New("falha ao preparar o banco do bot. Verifique a conexão e as permissões do PostgreSQL")
		}
		store := dashboardStore{db: db}
		quota, err := readGeminiQuota()
		if err != nil {
			return err
		}
		roleSources, err := readRoleSources(os.Getenv("ROLE_SOURCES"))
		if err != nil {
			return err
		}
		botCtx, stop := context.WithCancel(ctx)
		service := moderator{
			store: store, bot: bot, client: client, token: token, telegram: telegram,
			geminiKey:       strings.TrimSpace(os.Getenv("GEMINI_API_KEY")),
			ticketmasterKey: strings.TrimSpace(os.Getenv("TICKETMASTER_API_KEY")),
			geminiQuota:     quota,
			roleSources:     roleSources,
			python:          strings.TrimSpace(os.Getenv("NUDITY_PYTHON")),
		}
		done := make(chan struct{})
		go func() {
			defer close(done)
			service.run(botCtx)
		}()
		defer func() {
			stop()
			<-done
		}()
		if addr != "" {
			return runDashboard(ctx, addr, service)
		}
	}
	if err := notifyReady(); err != nil {
		return fmt.Errorf("falha ao sinalizar prontidão ao systemd: %w", err)
	}
	<-ctx.Done()
	return nil
}

type telegramBot struct {
	ID       int64  `json:"id"`
	Username string `json:"username"`
}

type telegramEndpoint struct {
	localURL url.URL
}

func parseTelegramEndpoint(raw string) (telegramEndpoint, error) {
	if raw == "" {
		return telegramEndpoint{}, nil
	}
	endpoint, err := url.Parse(raw)
	if err != nil || (endpoint.Scheme != "http" && endpoint.Scheme != "https") ||
		endpoint.Hostname() == "" || endpoint.User != nil || (endpoint.Path != "" && endpoint.Path != "/") ||
		endpoint.ForceQuery || endpoint.RawQuery != "" || strings.Contains(raw, "#") {
		return telegramEndpoint{}, errors.New("TELEGRAM_BOT_API_URL deve indicar a origem HTTP ou HTTPS do servidor local")
	}
	return telegramEndpoint{localURL: *endpoint}, nil
}

func (api telegramEndpoint) isLocal() bool {
	return api.localURL.Host != ""
}

func (api telegramEndpoint) identity(ctx context.Context, client *http.Client, token string) (telegramBot, error) {
	var bot telegramBot
	err := api.get(ctx, client, token, "getMe", nil, &bot)
	if err == nil && (bot.ID <= 0 || bot.Username == "") {
		err = errors.New("a API do Telegram não confirmou a identidade do bot")
	}
	return bot, err
}

func (api telegramEndpoint) get(ctx context.Context, client *http.Client, token, method string, params url.Values, result any) error {
	return api.request(ctx, client, token, method, http.MethodGet, params, result)
}

func (api telegramEndpoint) post(ctx context.Context, client *http.Client, token, method string, params url.Values, result any) error {
	return api.request(ctx, client, token, method, http.MethodPost, params, result)
}

func (api telegramEndpoint) request(ctx context.Context, client *http.Client, token, method, verb string, params url.Values, result any) error {
	endpoint := api.localURL
	if !api.isLocal() {
		endpoint = url.URL{Scheme: "https", Host: "api.telegram.org"}
	}
	endpoint.Path = "/bot" + token + "/" + method
	var data string
	if verb == http.MethodGet {
		endpoint.RawQuery = params.Encode()
	} else {
		data = params.Encode()
	}
	request, err := http.NewRequestWithContext(ctx, verb, endpoint.String(), strings.NewReader(data))
	if err != nil {
		return errors.New("falha ao preparar a solicitação ao Telegram")
	}
	if verb == http.MethodPost {
		request.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	}
	response, err := client.Do(request)
	if err != nil {
		// O erro HTTP pode incluir a URL com o token.
		return errors.New("falha ao conectar à API do Telegram")
	}
	defer response.Body.Close()

	if response.StatusCode != http.StatusOK {
		return fmt.Errorf("a API do Telegram retornou HTTP %d em %s", response.StatusCode, method)
	}

	body := struct {
		OK     bool `json:"ok"`
		Result any  `json:"result"`
	}{Result: result}
	if err := json.NewDecoder(response.Body).Decode(&body); err != nil {
		return errors.New("resposta inválida da API do Telegram")
	}
	if !body.OK || body.Result == nil {
		return errors.New("a API do Telegram recusou a solicitação")
	}
	return nil
}

func notifyReady() error {
	socket := os.Getenv("NOTIFY_SOCKET")
	if socket == "" {
		return nil
	}

	conn, err := net.DialTimeout("unixgram", socket, 2*time.Second)
	if err != nil {
		return err
	}
	defer conn.Close()
	if err := conn.SetWriteDeadline(time.Now().Add(2 * time.Second)); err != nil {
		return err
	}
	_, err = conn.Write([]byte("READY=1"))
	return err
}
