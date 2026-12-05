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

	client := &http.Client{
		Timeout: 10 * time.Second,
		CheckRedirect: func(_ *http.Request, _ []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
	bot, err := telegramIdentity(ctx, client, token)
	if err != nil {
		return err
	}
	log.Printf("Autenticação no Telegram confirmada para @%s", bot.Username)

	if addr := strings.TrimSpace(os.Getenv("DASHBOARD_ADDR")); addr != "" {
		return runDashboard(ctx, addr, client, token, bot)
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

func telegramIdentity(ctx context.Context, client *http.Client, token string) (telegramBot, error) {
	var bot telegramBot
	err := telegramGet(ctx, client, token, "getMe", nil, &bot)
	if err == nil && (bot.ID <= 0 || bot.Username == "") {
		err = errors.New("a API do Telegram não confirmou a identidade do bot")
	}
	return bot, err
}

func telegramGet(ctx context.Context, client *http.Client, token, method string, params url.Values, result any) error {
	endpoint := url.URL{Scheme: "https", Host: "api.telegram.org", Path: "/bot" + token + "/" + method, RawQuery: params.Encode()}
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint.String(), nil)
	if err != nil {
		return errors.New("falha ao preparar a solicitação ao Telegram")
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
