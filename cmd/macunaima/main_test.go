package main

import (
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"
)

type telegramTransportFunc func(*http.Request) (*http.Response, error)

func (f telegramTransportFunc) RoundTrip(request *http.Request) (*http.Response, error) {
	return f(request)
}

func TestTelegramIdentity(t *testing.T) {
	const token = "123:token-de-teste"

	t.Run("autentica com getMe", func(t *testing.T) {
		client := &http.Client{Transport: telegramTransportFunc(func(request *http.Request) (*http.Response, error) {
			if request.Method != http.MethodGet || request.URL.String() != "https://api.telegram.org/bot"+token+"/getMe" {
				t.Errorf("solicitação inesperada: %s %s", request.Method, request.URL)
			}
			return &http.Response{
				StatusCode: http.StatusOK,
				Body:       io.NopCloser(strings.NewReader(`{"ok":true,"result":{"id":123,"username":"MacunaimaBot"}}`)),
			}, nil
		})}
		bot, err := (telegramEndpoint{}).identity(t.Context(), client, token)
		if err != nil || bot.Username != "MacunaimaBot" || bot.ID != 123 {
			t.Fatalf("identidade inesperada: %+v, erro %v", bot, err)
		}
	})

	t.Run("omite token em falha de rede", func(t *testing.T) {
		client := &http.Client{Transport: telegramTransportFunc(func(request *http.Request) (*http.Response, error) {
			return nil, errors.New(request.URL.String())
		})}
		_, err := (telegramEndpoint{}).identity(t.Context(), client, token)
		if err == nil || strings.Contains(err.Error(), token) {
			t.Fatal("esperava erro de conexão com o token omitido")
		}
	})
}
