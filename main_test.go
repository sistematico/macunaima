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

func TestTelegramUsername(t *testing.T) {
	const token = "123:token-de-teste"

	t.Run("autentica com getMe", func(t *testing.T) {
		client := &http.Client{Transport: telegramTransportFunc(func(request *http.Request) (*http.Response, error) {
			if request.Method != http.MethodGet || request.URL.String() != "https://api.telegram.org/bot"+token+"/getMe" {
				t.Errorf("solicitação inesperada: %s %s", request.Method, request.URL)
			}
			return &http.Response{
				StatusCode: http.StatusOK,
				Body:       io.NopCloser(strings.NewReader(`{"ok":true,"result":{"username":"MacunaimaBot"}}`)),
			}, nil
		})}
		username, err := telegramUsername(t.Context(), client, token)
		if err != nil || username != "MacunaimaBot" {
			t.Fatalf("esperava MacunaimaBot, recebi %q, erro %v", username, err)
		}
	})

	t.Run("omite token em falha de rede", func(t *testing.T) {
		client := &http.Client{Transport: telegramTransportFunc(func(request *http.Request) (*http.Response, error) {
			return nil, errors.New(request.URL.String())
		})}
		_, err := telegramUsername(t.Context(), client, token)
		if err == nil || strings.Contains(err.Error(), token) {
			t.Fatal("esperava erro de conexão com o token omitido")
		}
	})
}
