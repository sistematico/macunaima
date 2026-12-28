package main

import (
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"testing"
	"time"
)

func testGroupCommands(t *testing.T, m moderator) {
	if err := m.store.trackBanGroup(t.Context(), -202, false); err != nil {
		t.Fatal(err)
	}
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
			case "123":
				result = `{"status":"administrator","can_restrict_members":true}`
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
			case "42", "43", "45":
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
				case strings.Contains(r.Form.Get("text"), "Pessoa banida:"):
					if r.Form.Get("text") != banNotice(telegramUser{ID: 456}, "spam repetido") || r.Form.Has("reply_parameters") || r.Form.Has("reply_to_message_id") {
						t.Fatalf("aviso de banimento inesperado: %v", r.Form)
					}
					calls[len(calls)-1] += " banimento"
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
	want := []string{"deleteMessage 42", "banChatMember 456", "deleteMessage 43", "sendMessage -202 banimento", "sendMessage 789", "sendMessage 790", "sendMessage -202 denúncia",
		"deleteMessage 45", "banChatMember 457", "deleteMessage 46", "sendMessage -202 /ban"}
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
		{"admin abre configurações", "/config@MacunaimaBot", "administrator", "🛡 Macunaíma"},
		{"membro não configura", "/config", "member", ""},
		{"admin recebe pong", "/ping@macunaimabot", "administrator", "pong · "},
		{"dono recebe pong", "/ping", "creator", "pong · "},
		{"membro não recebe pong", "/ping", "member", ""},
		{"membro não bane", "/ban", "member", ""},
		{"admin não denuncia", "/report", "administrator", ""},
		{"dono não denuncia", "/reportar", "creator", ""},
		{"admin alvo é isento", "/ban infração", "administrator", "Administradores são isentos de banimento."},
		{"membro não altera captcha", "/captcha 10", "member", ""},
		{"membro não apaga", "/del", "member", ""},
		{"membro não apaga com aviso", "/apagar sem spam", "member", ""},
		{"admin alvo é isento de /del", "/del@macunaimabot", "administrator", "Administradores são isentos de moderação."},
		{"admin alvo é isento de /apagar", "/apagar regras", "creator", "Administradores são isentos de moderação."},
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

func TestDeleteCommand(t *testing.T) {
	db := openDashboardTestDB(t)
	ctx := t.Context()
	const groupID = -100555
	if _, err := db.Exec(ctx, `INSERT INTO macunaima_groups (id, title) VALUES ($1, 'Grupo Mar')`, groupID); err != nil {
		t.Fatal(err)
	}
	store := dashboardStore{db: db}
	group, err := store.settings(ctx, groupID)
	if err != nil {
		t.Fatal(err)
	}

	var calls []string
	var notice url.Values
	failDelete := ""
	m := moderator{store: store, bot: telegramBot{ID: 123, Username: "MacunaimaBot"},
		client: &http.Client{Transport: telegramTransportFunc(func(r *http.Request) (*http.Response, error) {
			if err := r.ParseForm(); err != nil {
				t.Fatal(err)
			}
			if chat := r.Form.Get("chat_id"); chat != "-100555" {
				t.Fatalf("chamada fora do grupo: %v", r.Form)
			}
			method := r.URL.Path[strings.LastIndex(r.URL.Path, "/")+1:]
			result := "true"
			switch method {
			case "getChatMember":
				status := "member"
				if r.Form.Get("user_id") == "789" {
					status = "administrator"
				}
				result = `{"status":"` + status + `"}`
			case "deleteMessage":
				calls = append(calls, method+" "+r.Form.Get("message_id"))
				if r.Form.Get("message_id") == failDelete {
					return &http.Response{StatusCode: http.StatusBadRequest, Body: http.NoBody}, nil
				}
			case "sendMessage":
				calls = append(calls, method)
				notice = r.Form
				result = `{"message_id":99}`
			default:
				t.Fatalf("método inesperado: %s", method)
			}
			return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(`{"ok":true,"result":` + result + `}`))}, nil
		})}}
	send := func(id int64, text string, targetID int64, topic bool) {
		target := &telegramMessage{ID: targetID, From: &telegramUser{ID: 456, FirstName: "Ana <b>"}, Text: "compre já"}
		target.Chat.ID = groupID
		message := &telegramMessage{ID: id, Text: text, From: &telegramUser{ID: 789}, ReplyTo: target, ThreadID: 7, IsTopic: topic}
		message.Chat.ID, message.Chat.Type = groupID, "supergroup"
		if !m.handleCommand(ctx, group, message, time.Now()) {
			t.Fatalf("comando %q não foi tratado", text)
		}
	}

	send(51, "/del", 50, false)
	if want := []string{"deleteMessage 50", "deleteMessage 51"}; !slices.Equal(calls, want) {
		t.Fatalf("/del silencioso: chamadas=%v, esperava=%v", calls, want)
	}

	calls = nil
	send(53, "/apagar Leia as regras do grupo", 52, true)
	if want := []string{"deleteMessage 52", "deleteMessage 53", "sendMessage"}; !slices.Equal(calls, want) {
		t.Fatalf("/apagar com aviso: chamadas=%v, esperava=%v", calls, want)
	}
	if text := notice.Get("text"); !strings.Contains(text, `<a href="tg://user?id=456">Ana &lt;b&gt;</a>`) ||
		!strings.HasSuffix(text, "Leia as regras do grupo") || notice.Get("message_thread_id") != "7" || notice.Has("reply_parameters") {
		t.Fatalf("aviso incorreto: %v", notice)
	}

	calls, failDelete = nil, "54"
	send(55, "/del aviso", 54, false)
	if len(calls) != 2 || calls[0] != "deleteMessage 54" || calls[1] != "sendMessage" ||
		!strings.Contains(notice.Get("text"), "Não consegui apagar a mensagem") {
		t.Fatalf("falha ao apagar não foi informada ao administrador: %v, %v", calls, notice)
	}

	events, err := store.events(ctx, groupID, 0)
	if err != nil {
		t.Fatal(err)
	}
	deleted := func(id int64, detail string) bool {
		return slices.ContainsFunc(events, func(event dashboardEvent) bool {
			return event.Kind == "Mensagem apagada por administrador" && event.MessageID == id && strings.Contains(event.Detail, detail)
		})
	}
	if !deleted(50, "/del · usuário Ana <b> (ID 456) · comando 51") || !deleted(52, "aviso: Leia as regras do grupo") ||
		!slices.ContainsFunc(events, func(event dashboardEvent) bool {
			return event.Kind == "Falha ao apagar mensagem com /del" && event.MessageID == 54
		}) {
		t.Fatalf("auditoria incompleta: %+v", events)
	}
}

func TestBanNotice(t *testing.T) {
	got := banNotice(telegramUser{ID: 456, FirstName: "Ana & Bia"}, "<spam>")
	want := `<b>Banimento permanente</b>
Pessoa banida: <a href="tg://user?id=456">Ana &amp; Bia</a>
Motivo: &lt;spam&gt;`
	if got != want {
		t.Fatalf("aviso inesperado: %q", got)
	}
}
