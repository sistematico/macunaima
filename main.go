package main

import (
	"context"
	"encoding/json"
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
	username, err := telegramUsername(ctx, client, token)
	if err != nil {
		return err
	}
	log.Printf("Autenticação no Telegram confirmada para @%s", username)
	if err := notifyReady(); err != nil {
		return fmt.Errorf("falha ao sinalizar prontidão ao systemd: %w", err)
	}
	<-ctx.Done()
	return nil
}

func telegramUsername(ctx context.Context, client *http.Client, token string) (string, error) {
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, "https://api.telegram.org/bot"+url.PathEscape(token)+"/getMe", nil)
	if err != nil {
		return "", fmt.Errorf("falha ao preparar a solicitação ao Telegram")
	}
	response, err := client.Do(request)
	if err != nil {
		// O erro HTTP pode incluir a URL com o token.
		return "", fmt.Errorf("falha ao conectar à API do Telegram")
	}
	defer response.Body.Close()

	if response.StatusCode != http.StatusOK {
		return "", fmt.Errorf("a API do Telegram retornou HTTP %d ao validar o bot", response.StatusCode)
	}

	var bot struct {
		OK     bool `json:"ok"`
		Result struct {
			Username string `json:"username"`
		} `json:"result"`
	}
	if err := json.NewDecoder(response.Body).Decode(&bot); err != nil {
		return "", fmt.Errorf("resposta inválida da API do Telegram")
	}
	if !bot.OK || bot.Result.Username == "" {
		return "", fmt.Errorf("a API do Telegram não confirmou a identidade do bot")
	}
	return bot.Result.Username, nil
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
