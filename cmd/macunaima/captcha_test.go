package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"path"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
)

func TestWelcomeCaptcha(t *testing.T) {
	db := openDashboardTestDB(t)
	ctx := t.Context()
	store := dashboardStore{db: db}
	if _, err := db.Exec(ctx, `
		INSERT INTO macunaima_groups (id, title, captcha_enabled, log_channel_id)
		VALUES (-101, 'Grupo Rio', true, -303), (-202, 'Grupo Serra', false, -404)`); err != nil {
		t.Fatal(err)
	}

	const userID, promptID = 456, 77
	const groupID, disabledGroupID = -101, -202
	var until int64
	var deleted, banned, released int
	var callbackText string
	var rejectRelease bool
	var status = "member"
	service := moderator{store: store, bot: telegramBot{ID: 123}}
	service.client = &http.Client{Transport: telegramTransportFunc(func(r *http.Request) (*http.Response, error) {
		if err := r.ParseForm(); err != nil {
			t.Fatal(err)
		}
		method := path.Base(r.URL.Path)
		if method != "answerCallbackQuery" && r.Form.Get("chat_id") != strconv.Itoa(groupID) {
			t.Fatalf("%s: grupo inesperado %s", method, r.Form.Get("chat_id"))
		}

		result := "true"
		switch method {
		case "getChatMember":
			result = fmt.Sprintf(`{"status":%q,"is_member":true,"until_date":%d}`, status, until)
		case "restrictChatMember":
			var permissions map[string]bool
			if err := json.Unmarshal([]byte(r.Form.Get("permissions")), &permissions); err != nil ||
				r.Form.Get("user_id") != strconv.Itoa(userID) {
				t.Fatalf("restrição inesperada: %v", r.Form)
			}
			if permissions["can_send_messages"] {
				if rejectRelease {
					return &http.Response{StatusCode: http.StatusBadGateway, Body: http.NoBody}, nil
				}
				status = "member"
				released++
			} else {
				date, err := strconv.ParseInt(r.Form.Get("until_date"), 10, 64)
				if err != nil || time.Until(time.Unix(date, 0)) < captchaTimeout {
					t.Fatalf("prazo da restrição inválido: %d", date)
				}
				status, until = "restricted", date
			}
		case "sendMessage":
			var keyboard struct {
				Rows [][]struct {
					Text string `json:"text"`
					Data string `json:"callback_data"`
				} `json:"inline_keyboard"`
			}
			if status != "restricted" || !strings.Contains(r.Form.Get("text"), "Ana &amp; Leo") ||
				json.Unmarshal([]byte(r.Form.Get("reply_markup")), &keyboard) != nil ||
				len(keyboard.Rows) != 1 || len(keyboard.Rows[0]) != 4 {
				t.Fatalf("mensagem de boas-vindas inesperada: %v", r.Form)
			}
			for _, button := range keyboard.Rows[0] {
				if button.Data != fmt.Sprintf("captcha:%d:%s", userID, button.Text) {
					t.Fatalf("botão inesperado: %+v", button)
				}
			}
			result = fmt.Sprintf(`{"message_id":%d}`, promptID)
		case "deleteMessage":
			if r.Form.Get("message_id") != strconv.Itoa(promptID) {
				t.Fatalf("remoção inesperada: %v", r.Form)
			}
			deleted++
		case "banChatMember":
			date, err := strconv.ParseInt(r.Form.Get("until_date"), 10, 64)
			if err != nil || time.Until(time.Unix(date, 0)) < 30*time.Second {
				t.Fatalf("banimento deveria ser temporário: %v", r.Form)
			}
			status = "kicked"
			banned++
		case "answerCallbackQuery":
			callbackText = r.Form.Get("text")
		default:
			t.Fatalf("método inesperado: %s", method)
		}
		return &http.Response{StatusCode: http.StatusOK,
			Body: io.NopCloser(strings.NewReader(`{"ok":true,"result":` + result + `}`))}, nil
	})}

	join := telegramMemberUpdate{
		Chat: telegramChat{ID: disabledGroupID, Type: "supergroup"},
		Date: time.Now().Unix(),
		Old:  telegramMember{Status: "left"},
		New:  telegramMember{Status: "member", User: telegramUser{ID: userID, FirstName: "Ana & Leo"}},
	}
	if !service.handleUpdate(ctx, telegramUpdate{ID: 1, ChatMember: &join}) {
		t.Fatal("grupo com captcha desativado deveria ser ignorado")
	}
	join.Chat.ID = groupID

	start := func(updateID int64) welcomeCaptcha {
		t.Helper()
		status = "member"
		if !service.handleUpdate(ctx, telegramUpdate{ID: updateID, ChatMember: &join}) {
			t.Fatal("falha ao receber novo membro")
		}
		challenge, err := store.captcha(ctx, groupID, userID)
		if err != nil || challenge.MessageID != promptID || status != "restricted" {
			t.Fatalf("captcha não publicado: %+v, %v", challenge, err)
		}
		return challenge
	}
	challenge := start(2)
	if !service.handleUpdate(ctx, telegramUpdate{ID: 2, ChatMember: &join}) || deleted != 0 {
		t.Fatal("reentrega da mesma atualização alterou o desafio")
	}

	click := func(chat telegramChat, from, messageID, answer int) {
		t.Helper()
		service.handleUpdate(ctx, telegramUpdate{CallbackQuery: &telegramCallback{
			ID: "click", From: telegramUser{ID: int64(from)},
			Message: &telegramMessage{Chat: chat, ID: int64(messageID)},
			Data:    fmt.Sprintf("captcha:%d:%d", userID, answer),
		}})
	}
	click(join.Chat, 999, promptID, challenge.Answer)
	if !strings.Contains(callbackText, "outro membro") || released != 0 {
		t.Fatalf("resposta de outro membro aceita: %q", callbackText)
	}
	click(telegramChat{ID: disabledGroupID, Type: "supergroup"}, userID, promptID, challenge.Answer)
	click(join.Chat, userID, promptID+1, challenge.Answer)
	if released != 0 {
		t.Fatal("resposta em outro grupo ou mensagem aceitou o captcha")
	}
	click(join.Chat, userID, promptID, challenge.Answer)
	if released != 1 || deleted != 1 || !strings.Contains(callbackText, "correta") {
		t.Fatalf("captcha correto não liberou o membro: %q", callbackText)
	}
	if _, err := store.captcha(ctx, groupID, userID); !errors.Is(err, pgx.ErrNoRows) {
		t.Fatalf("captcha concluído permaneceu pendente: %v", err)
	}

	challenge = start(3)
	click(join.Chat, userID, promptID, challenge.Answer+1)
	if banned != 1 || deleted != 2 {
		t.Fatal("resposta incorreta não removeu o membro")
	}

	start(4)
	if _, err := db.Exec(ctx, `UPDATE macunaima_welcome_captchas SET expires_at = now() - interval '1 second'`); err != nil {
		t.Fatal(err)
	}
	service.sweepCaptchas(ctx)
	if banned != 2 || deleted != 3 {
		t.Fatal("expiração não removeu o membro")
	}

	challenge = start(5)
	status = "administrator"
	click(join.Chat, userID, promptID, challenge.Answer+1)
	if banned != 2 || released != 1 || deleted != 4 {
		t.Fatal("captcha alterou permissões de administrador")
	}

	challenge = start(6)
	rejectRelease = true
	click(join.Chat, userID, promptID, challenge.Answer)
	pending, err := store.captcha(ctx, groupID, userID)
	if err != nil || pending.Outcome != captchaApproved || released != 1 || deleted != 4 {
		t.Fatalf("falha do Telegram não preservou aprovação pendente: %+v, %v", pending, err)
	}
	if _, err := db.Exec(ctx, `
		UPDATE macunaima_welcome_captchas
		SET retry_at = now(), expires_at = now() - interval '1 second'`); err != nil {
		t.Fatal(err)
	}
	rejectRelease = false
	service.sweepCaptchas(ctx)
	if released != 2 || deleted != 5 || banned != 2 {
		t.Fatal("nova tentativa depois do prazo não respeitou a aprovação já registrada")
	}

	start(7)
	if _, err := db.Exec(ctx, `UPDATE macunaima_groups SET captcha_enabled = false WHERE id = $1`, groupID); err != nil {
		t.Fatal(err)
	}
	service.sweepCaptchas(ctx)
	if released != 3 || deleted != 6 || banned != 2 {
		t.Fatal("desativar o captcha não liberou o membro pendente")
	}
}
