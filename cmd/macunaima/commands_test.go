package main

import (
	"encoding/json"
	"io"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"
)

func testGroupCommands(t *testing.T, m moderator) {
	var calls []string
	m.client = &http.Client{Transport: telegramTransportFunc(func(r *http.Request) (*http.Response, error) {
		if err := r.ParseForm(); err != nil {
			t.Fatal(err)
		}
		method := r.URL.Path[strings.LastIndex(r.URL.Path, "/")+1:]
		chat := r.Form.Get("chat_id")
		if method != "sendMessage" && chat != "-202" {
			t.Fatalf("método %s chamado fora do grupo: %s", method, chat)
		}
		result := "true"
		switch method {
		case "getChatMember":
			switch r.Form.Get("user_id") {
			case "456", "457":
				result = `{"status":"member"}`
			case "789":
				result = `{"status":"creator"}`
			default:
				t.Fatalf("membro inesperado: %v", r.Form)
			}
		case "banChatMember":
			if user := r.Form.Get("user_id"); (user != "456" && user != "457") || r.Form.Has("until_date") {
				t.Fatalf("banimento permanente inesperado: %v", r.Form)
			}
			calls = append(calls, method+" "+r.Form.Get("user_id"))
		case "deleteMessage":
			id := r.Form.Get("message_id")
			calls = append(calls, method+" "+id)
			switch id {
			case "43":
			case "46":
				return &http.Response{StatusCode: http.StatusForbidden, Body: http.NoBody}, nil
			default:
				t.Fatalf("mensagem incorreta para remoção: %v", r.Form)
			}
		case "getChatAdministrators":
			result = `[{"status":"creator","user":{"id":789}},{"status":"administrator","user":{"id":790}},{"status":"administrator","user":{"id":123,"is_bot":true}}]`
		case "sendMessage":
			calls = append(calls, method+" "+chat)
			switch chat {
			case "789", "790":
				if !strings.Contains(r.Form.Get("text"), "Grupo Serra (-202)") || !strings.Contains(r.Form.Get("text"), "Mensagem: 42") {
					t.Fatalf("denúncia sem referência ao grupo e à mensagem: %v", r.Form)
				}
				if chat == "789" {
					return &http.Response{StatusCode: http.StatusForbidden, Body: http.NoBody}, nil
				}
			case "-202":
				switch {
				case strings.Contains(r.Form.Get("text"), "1 de 2 administradores"):
					calls[len(calls)-1] += " denúncia"
				case strings.Contains(r.Form.Get("text"), "O banimento foi confirmado, mas não consegui apagar o comando /ban"):
					calls[len(calls)-1] += " /ban"
				default:
					t.Fatalf("resposta inesperada: %v", r.Form)
				}
			default:
				t.Fatalf("destino inesperado: %s", chat)
			}
			result = `{"message_id":77}`
		default:
			t.Fatalf("método inesperado: %s", method)
		}
		return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(`{"ok":true,"result":` + result + `}`))}, nil
	})}
	var message telegramMessage
	if err := json.Unmarshal([]byte(`{"message_id":43,"chat":{"id":-202,"type":"supergroup"},"from":{"id":789},"text":"/ban spam repetido","reply_to_message":{"message_id":42,"chat":{"id":-202,"type":"supergroup"},"from":{"id":456}}}`), &message); err != nil {
		t.Fatal(err)
	}
	m.moderate(t.Context(), &message)
	message.EditDate = time.Now().Unix()
	m.moderate(t.Context(), &message)
	message.ID, message.From.ID, message.Text, message.EditDate = 44, 456, "/reportar", 0
	m.moderate(t.Context(), &message)
	message.ID, message.From.ID, message.Text = 46, 789, "/ban"
	message.ReplyTo.ID, message.ReplyTo.From.ID = 45, 457
	m.moderate(t.Context(), &message)
	want := []string{"banChatMember 456", "deleteMessage 43", "sendMessage 789", "sendMessage 790", "sendMessage -202 denúncia",
		"banChatMember 457", "deleteMessage 46", "sendMessage -202 /ban"}
	if !slices.Equal(calls, want) {
		t.Fatalf("chamadas=%v, esperava=%v", calls, want)
	}
	events, err := m.store.events(t.Context(), -202, 0)
	if err != nil || !slices.ContainsFunc(events, func(event dashboardEvent) bool {
		return event.Kind == "Autor banido" && event.MessageID == 42 && strings.Contains(event.Detail, "motivo: spam repetido")
	}) {
		t.Fatalf("banimento sem motivo na auditoria do grupo: %v, %v", events, err)
	}
	if !slices.ContainsFunc(events, func(event dashboardEvent) bool {
		return event.Kind == "Autor banido" && event.MessageID == 45
	}) || !slices.ContainsFunc(events, func(event dashboardEvent) bool {
		return event.Kind == "Falha ao remover o comando /ban" && event.MessageID == 46 && strings.Contains(event.Detail, "HTTP 403")
	}) {
		t.Fatalf("banimento confirmado e falha de remoção ausentes da auditoria: %v", events)
	}
}

func TestCommandPermissions(t *testing.T) {
	for _, tc := range []struct {
		name, command, status, reply string
	}{
		{"admin recebe pong", "/ping@macunaimabot", "administrator", "pong · "},
		{"dono recebe pong", "/ping", "creator", "pong · "},
		{"membro não recebe pong", "/ping", "member", ""},
		{"membro não bane", "/ban", "member", ""},
		{"admin não denuncia", "/report", "administrator", ""},
		{"dono não denuncia", "/reportar", "creator", ""},
		{"admin alvo é isento", "/ban infração", "administrator", "Administradores são isentos de banimento."},
		{"membro não altera captcha", "/captcha 10", "member", ""},
		{"admin consulta captcha", "/captcha", "administrator", "Captcha desativado. Prazo para responder: 5 minutos."},
		{"admin informa prazo inválido", "/captcha 1441", "creator", "Informe um prazo de 1 a 1440 minutos."},
		{"admin informa prazo não numérico", "/captcha dez", "administrator", "Informe um prazo de 1 a 1440 minutos."},
	} {
		t.Run(tc.name, func(t *testing.T) {
			const groupID = -100123456
			var reply string
			m := moderator{
				bot: telegramBot{ID: 123, Username: "MacunaimaBot"},
				client: &http.Client{Transport: telegramTransportFunc(func(r *http.Request) (*http.Response, error) {
					var result string
					switch {
					case strings.HasSuffix(r.URL.Path, "/getChatMember"):
						if r.URL.Query().Get("chat_id") != "-100123456" {
							t.Fatalf("consulta a outro grupo: %v", r.URL.Query())
						}
						result = `{"status":"` + tc.status + `"}`
					case strings.HasSuffix(r.URL.Path, "/sendMessage"):
						if err := r.ParseForm(); err != nil || r.PostForm.Get("chat_id") != "-100123456" {
							t.Fatalf("resposta fora do grupo: %v", r.PostForm)
						}
						reply = r.PostForm.Get("text")
						result = `{"message_id":77}`
					default:
						t.Fatalf("método inesperado: %s", r.URL.Path)
					}
					return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(`{"ok":true,"result":` + result + `}`))}, nil
				})},
			}
			target := &telegramMessage{ID: 41, From: &telegramUser{ID: 456}}
			target.Chat.ID = groupID
			message := &telegramMessage{ID: 42, Text: tc.command, From: &telegramUser{ID: 789}, ReplyTo: target}
			message.Chat.ID, message.Chat.Type = groupID, "supergroup"
			group := dashboardGroup{ID: groupID}
			group.Captcha.TimeoutMinutes = 5
			handled := m.handleCommand(t.Context(), group, message, time.Now())
			if handled != (tc.reply != "") || (tc.reply == "" && reply != "") || !strings.HasPrefix(reply, tc.reply) {
				t.Fatalf("comando tratado=%v, resposta=%q, prefixo esperado=%q", handled, reply, tc.reply)
			}
		})
	}
}
