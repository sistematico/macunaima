package main

import (
	"errors"
	"io"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"
)

func testAdminMediaDebug(t *testing.T, m moderator) {
	var analyzed, notified int
	m.client = &http.Client{Transport: telegramTransportFunc(func(r *http.Request) (*http.Response, error) {
		if err := r.ParseForm(); err != nil {
			t.Fatal(err)
		}
		var result string
		switch {
		case strings.HasSuffix(r.URL.Path, "/getChatMember"):
			result = `{"status":"administrator"}`
		case strings.HasSuffix(r.URL.Path, "/getFile"):
			analyzed++
			return &http.Response{StatusCode: http.StatusBadGateway, Body: http.NoBody}, nil
		case strings.HasSuffix(r.URL.Path, "/getChatAdministrators"):
			result = `[{"status":"administrator","user":{"id":1234}}]`
		case strings.HasSuffix(r.URL.Path, "/sendMessage"):
			notified++
			body := r.PostForm.Get("text")
			if r.PostForm.Get("chat_id") != "1234" ||
				!strings.Contains(body, "Mensagem: "+strconv.Itoa(44+notified)) ||
				!strings.Contains(body, "Falha na análise de nudez") {
				t.Fatalf("notificação inesperada: %v", r.PostForm)
			}
			result = `{"message_id":77}`
		default:
			t.Fatalf("método inesperado para mídia isenta: %s", r.URL.Path)
		}
		return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(`{"ok":true,"result":` + result + `}`))}, nil
	})}
	message := telegramMessage{
		ID: 45, From: &telegramUser{ID: 1234}, Caption: "Legenda isenta",
		Photos: []telegramFile{{ID: "foto"}},
	}
	message.Chat.ID, message.Chat.Type = -101, "supergroup"
	m.moderate(t.Context(), &message)
	message.ID = 46
	message.SenderChat = &struct {
		ID int64 `json:"id"`
	}{ID: -101}
	m.moderate(t.Context(), &message)
	if analyzed != 2 || notified != 2 {
		t.Fatalf("mídias analisadas=%d, notificações=%d, esperava 2 de cada", analyzed, notified)
	}
}

func TestMediaDebugNotifiesOnlyGroupAdmins(t *testing.T) {
	for _, result := range []struct {
		mediaType, expected string
		nude                bool
		err                 error
	}{
		{"foto", "Nudez detectada.", true, nil},
		{"vídeo", "Nenhuma nudez detectada.", false, nil},
		{"vídeo", "Falha na análise de nudez. mídia excede 20 MB", false, errors.New("mídia excede 20 MB")},
	} {
		t.Run(result.expected, func(t *testing.T) {
			var recipients []string
			m := moderator{bot: telegramBot{ID: 123}, client: &http.Client{
				Transport: telegramTransportFunc(func(r *http.Request) (*http.Response, error) {
					if err := r.ParseForm(); err != nil {
						t.Fatal(err)
					}
					var response string
					switch {
					case strings.HasSuffix(r.URL.Path, "/getChatAdministrators"):
						if r.Form.Get("chat_id") != "-101" {
							t.Fatalf("consulta de administradores fora do grupo: %v", r.Form)
						}
						response = `[{"status":"creator","user":{"id":789}},{"status":"administrator","user":{"id":790}},{"status":"administrator","user":{"id":123,"is_bot":true}},{"status":"member","user":{"id":456}}]`
					case strings.HasSuffix(r.URL.Path, "/sendMessage"):
						recipients = append(recipients, r.PostForm.Get("chat_id"))
						body := r.PostForm.Get("text")
						for _, expected := range []string{
							"Grupo: -101", "Mensagem: 42", "Mídia: " + result.mediaType, "Tempo de análise: 12 ms", "Resultado: " + result.expected,
						} {
							if !strings.Contains(body, expected) {
								t.Errorf("notificação sem %q: %q", expected, body)
							}
						}
						if r.PostForm.Get("chat_id") == "789" {
							return &http.Response{StatusCode: http.StatusForbidden, Body: http.NoBody}, nil
						}
						response = `{"message_id":77}`
					default:
						t.Fatalf("método inesperado: %s", r.URL.Path)
					}
					return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(`{"ok":true,"result":` + response + `}`))}, nil
				}),
			}}
			m.sendMediaDebug(t.Context(), -101, 42, result.mediaType, 12*time.Millisecond, result.nude, result.err)
			if !slices.Equal(recipients, []string{"789", "790"}) {
				t.Fatalf("destinatários inesperados: %v", recipients)
			}
		})
	}
}
