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
	if _, err := db.Exec(ctx, `UPDATE macunaima_groups SET welcome='{"Enabled":true,"Text":"Olá, {nome}"}' WHERE id=-101`); err != nil {
		t.Fatal(err)
	}
	welcomes := 0
	var until int64
	var deleted, banned, released int
	var callbackText string
	var rejectRelease bool
	var status = "member"
	timeoutMinutes, choiceCount, reentryMinutes := 5, 4, 1
	wantBanMinutes := 1
	mode := captchaMath
	var customAnswer, codeAnswer int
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
			result = fmt.Sprintf(`{"user":{"id":456,"first_name":"Ana & Leo"},"status":%q,"is_member":true,"until_date":%d}`, status, until)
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
				want := time.Duration(2*timeoutMinutes) * time.Minute
				if remaining := time.Until(time.Unix(date, 0)); err != nil || remaining < want-5*time.Second || remaining > want {
					t.Fatalf("prazo da restrição inválido: %d", date)
				}
				status, until = "restricted", date
			}
		case "sendMessage":
			if r.Form.Get("text") == `Olá, <a href="tg://user?id=456">Ana &amp; Leo</a>` {
				if status != "member" {
					t.Fatal("boas-vindas antes da aprovação")
				}
				welcomes++
				result = `{"message_id":80}`
				break
			}
			var keyboard struct {
				Rows [][]struct {
					Text string `json:"text"`
					Data string `json:"callback_data"`
				} `json:"inline_keyboard"`
			}
			if status != "restricted" || !strings.Contains(r.Form.Get("text"), "Ana &amp; Leo") ||
				!strings.Contains(r.Form.Get("text"), "Você tem "+captchaMinutes(timeoutMinutes)) ||
				!strings.Contains(r.Form.Get("text"), "voltar após "+captchaMinutes(reentryMinutes)) ||
				json.Unmarshal([]byte(r.Form.Get("reply_markup")), &keyboard) != nil {
				t.Fatalf("mensagem de boas-vindas inesperada: %v", r.Form)
			}
			if mode == captchaCustom {
				if len(keyboard.Rows) != choiceCount || !strings.Contains(r.Form.Get("text"), "Qual &lt;cidade&gt; &amp; capital?") {
					t.Fatalf("pergunta personalizada inesperada: %v", r.Form)
				}
				customAnswer = -1
				for i, row := range keyboard.Rows {
					if len(row) != 1 || row[0].Data != fmt.Sprintf("captcha:%d:%d", userID, i) {
						t.Fatalf("alternativa personalizada inesperada: %+v", row)
					}
					switch row[0].Text {
					case "Brasília", "Brasília (DF)":
						if customAnswer != -1 {
							t.Fatal("desafio publicou mais de uma resposta correta")
						}
						customAnswer = i
					case "Goiânia":
					default:
						t.Fatalf("alternativa personalizada inesperada: %+v", row)
					}
				}
				if customAnswer == -1 {
					t.Fatal("desafio sem resposta correta")
				}
				result = fmt.Sprintf(`{"message_id":%d}`, promptID)
				break
			}
			if len(keyboard.Rows) != 1 || len(keyboard.Rows[0]) != choiceCount {
				t.Fatalf("teclado numérico inesperado: %+v", keyboard)
			}
			seen := make(map[string]bool)
			for _, button := range keyboard.Rows[0] {
				if seen[button.Text] || button.Data != fmt.Sprintf("captcha:%d:%s", userID, button.Text) {
					t.Fatalf("botão inesperado: %+v", button)
				}
				seen[button.Text] = true
			}
			if mode == captchaCode {
				codeAnswer = 0
				for code := range seen {
					if strings.Contains(r.Form.Get("text"), "código "+code+"?") {
						codeAnswer, _ = strconv.Atoi(code)
					}
				}
				if codeAnswer < 1000 || codeAnswer > 9999 {
					t.Fatalf("código não consta entre as alternativas: %v", r.Form)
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
			want := time.Duration(wantBanMinutes) * time.Minute
			if remaining := time.Until(time.Unix(date, 0)); err != nil || remaining < want-5*time.Second || remaining > want {
				t.Fatalf("prazo de banimento deveria ser de %d minutos: %v", wantBanMinutes, r.Form)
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
		want := time.Duration(timeoutMinutes) * time.Minute
		if remaining := time.Until(challenge.ExpiresAt); remaining < want-5*time.Second || remaining > want ||
			challenge.ReentryMinutes != reentryMinutes {
			t.Fatalf("captcha publicado com prazos inesperados: %+v", challenge)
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
	if welcomes != 1 || released != 1 || deleted != 1 || !strings.Contains(callbackText, "correta") {
		t.Fatalf("captcha correto não liberou o membro: %q", callbackText)
	}
	if _, err := store.captcha(ctx, groupID, userID); !errors.Is(err, pgx.ErrNoRows) {
		t.Fatalf("captcha concluído permaneceu pendente: %v", err)
	}

	setPreferences := func(timeout, choices, reentry int) {
		t.Helper()
		if _, err := db.Exec(ctx, `
			UPDATE macunaima_groups
			SET captcha_timeout_minutes = $2, captcha_choices = $3, captcha_reentry_minutes = $4
			WHERE id = $1`, groupID, timeout, choices, reentry); err != nil {
			t.Fatal(err)
		}
		timeoutMinutes, choiceCount, reentryMinutes = timeout, choices, reentry
	}
	setPreferences(12, 6, 15)
	challenge = start(3)
	setPreferences(1, 2, 7)
	wantBanMinutes = 15
	click(join.Chat, userID, promptID, challenge.Answer+1)
	if banned != 1 || deleted != 2 || !strings.Contains(callbackText, "15 minutos") {
		t.Fatalf("resposta incorreta não aplicou o tempo de espera original: %q", callbackText)
	}

	start(4)
	wantBanMinutes = 7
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

	mode = captchaCustom
	if _, err := db.Exec(ctx, `
		UPDATE macunaima_groups SET captcha_enabled = true, captcha_mode = 'custom', captcha_questions =
		  '[{"prompt":"Qual <cidade> & capital?","correct":["Brasília","Brasília (DF)"],"wrong":["Goiânia"]}]'
		WHERE id = $1`, groupID); err != nil {
		t.Fatal(err)
	}
	challenge = start(8)
	if challenge.Answer != customAnswer {
		t.Fatalf("resposta persistida %d difere do botão correto %d", challenge.Answer, customAnswer)
	}
	if _, err := db.Exec(ctx, `UPDATE macunaima_groups
		SET captcha_mode = 'code', captcha_questions = '[]' WHERE id = $1`, groupID); err != nil {
		t.Fatal(err)
	}
	click(join.Chat, userID, promptID, customAnswer)
	if released != 4 || deleted != 7 || !strings.Contains(callbackText, "correta") {
		t.Fatalf("alterar as perguntas afetou o desafio pendente: %q", callbackText)
	}

	mode = captchaCode
	challenge = start(9)
	if challenge.Answer != codeAnswer {
		t.Fatalf("resposta persistida %d difere do código publicado %d", challenge.Answer, codeAnswer)
	}
	click(join.Chat, userID, promptID, codeAnswer)
	if released != 5 || deleted != 8 || !strings.Contains(callbackText, "correta") {
		t.Fatalf("código correto não liberou o membro: %q", callbackText)
	}
}

func TestCaptchaSettingsMigration(t *testing.T) {
	db := openDashboardTestDB(t)
	ctx := t.Context()
	if _, err := db.Exec(ctx, `
		ALTER TABLE macunaima_groups DROP COLUMN captcha_timeout_minutes, DROP COLUMN captcha_choices,
			DROP COLUMN captcha_reentry_minutes, DROP COLUMN captcha_mode, DROP COLUMN captcha_questions;
		ALTER TABLE macunaima_welcome_captchas DROP COLUMN reentry_minutes;
		INSERT INTO macunaima_groups (id, title, captcha_enabled) VALUES (-101, 'Grupo Rio', true);
		INSERT INTO macunaima_welcome_captchas
			(group_id, user_id, update_id, message_id, answer, expires_at, restricted_until)
		VALUES (-101, 456, 1, 77, 9, '2030-01-01 00:00:00Z', 1893456300);`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(ctx, dashboardSchema); err != nil {
		t.Fatal(err)
	}
	store := dashboardStore{db: db}
	group, err := store.settings(ctx, -101)
	if err != nil || !group.CaptchaEnabled || group.Captcha.TimeoutMinutes != 5 || group.Captcha.Choices != 4 ||
		group.Captcha.ReentryMinutes != 1 || group.Captcha.Mode != captchaMath || len(group.Captcha.Questions) != 0 {
		t.Fatalf("configuração anterior não preservada: %+v, %v", group, err)
	}
	challenge, err := store.captcha(ctx, -101, 456)
	if err != nil || challenge.MessageID != 77 || challenge.Answer != 9 || challenge.ReentryMinutes != 1 ||
		challenge.ExpiresAt.Unix() != 1893456000 || challenge.RestrictedUntil != 1893456300 {
		t.Fatalf("desafio anterior não preservado: %+v, %v", challenge, err)
	}
}

func TestCaptchaMinutes(t *testing.T) {
	for minutes, want := range map[int]string{
		1: "1 minuto", 30: "30 minutos", 60: "1 hora", 61: "1 hora e 1 minuto",
		150: "2 horas e 30 minutos", 1440: "24 horas",
	} {
		if got := captchaMinutes(minutes); got != want {
			t.Errorf("captchaMinutes(%d) = %q, esperava %q", minutes, got, want)
		}
	}
}

func TestCaptchaTimeoutCommand(t *testing.T) {
	db := openDashboardTestDB(t)
	ctx := t.Context()
	// Simula um banco criado quando o prazo máximo era de 30 minutos.
	if _, err := db.Exec(ctx, `
		ALTER TABLE macunaima_groups DROP CONSTRAINT macunaima_groups_captcha_timeout_range,
			ADD CONSTRAINT macunaima_groups_captcha_timeout_minutes_check CHECK (captcha_timeout_minutes BETWEEN 1 AND 30);
		INSERT INTO macunaima_groups (id, title, captcha_enabled) VALUES (-101, 'Grupo Rio', true), (-102, 'Grupo Sul', true);`); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if _, err := db.Exec(ctx, dashboardSchema); err != nil {
			t.Fatal(err)
		}
	}
	store := dashboardStore{db: db}
	if err := store.setCaptchaTimeout(ctx, -101, maxCaptchaTimeoutMinutes+1, ""); err == nil {
		t.Fatal("o banco aceitou um prazo acima do limite")
	}

	var replies []string
	m := moderator{store: store, bot: telegramBot{ID: 123, Username: "MacunaimaBot"},
		client: &http.Client{Transport: telegramTransportFunc(func(r *http.Request) (*http.Response, error) {
			if err := r.ParseForm(); err != nil {
				t.Fatal(err)
			}
			result := `{"message_id":77}`
			switch {
			case strings.HasSuffix(r.URL.Path, "/getChatMember"):
				result = `{"status":"administrator"}`
			case strings.HasSuffix(r.URL.Path, "/sendMessage"):
				replies = append(replies, r.Form.Get("text"))
			default:
				t.Fatalf("método inesperado: %s", r.URL.Path)
			}
			return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(`{"ok":true,"result":` + result + `}`))}, nil
		})}}
	group, err := store.settings(ctx, -101)
	if err != nil {
		t.Fatal(err)
	}
	message := &telegramMessage{ID: 42, Text: "/captcha 1440", From: &telegramUser{ID: 789}}
	message.Chat.ID, message.Chat.Type = -101, "supergroup"
	if !m.handleCommand(ctx, group, message, time.Now()) || len(replies) != 1 || !strings.Contains(replies[0], "24 horas") {
		t.Fatalf("comando /captcha não confirmou o novo prazo: %v", replies)
	}
	group, err = store.settings(ctx, -101)
	if err != nil || group.Captcha.TimeoutMinutes != 1440 {
		t.Fatalf("prazo não gravado: %+v, %v", group.Captcha, err)
	}
	other, err := store.settings(ctx, -102)
	if err != nil || other.Captcha.TimeoutMinutes != 5 {
		t.Fatalf("prazo vazou para outro grupo: %+v, %v", other.Captcha, err)
	}
	events, err := store.events(ctx, -101, 0)
	if err != nil || len(events) != 2 || events[0].Kind != "Resposta enviada /captcha" || events[1].Kind != "settings" ||
		!strings.Contains(events[1].Detail, "24 horas") || !strings.Contains(events[1].Detail, "administrador 789") {
		t.Fatalf("alteração ausente da auditoria: %+v, %v", events, err)
	}
	if !m.handleCommand(ctx, group, message, time.Now()) {
		t.Fatal("comando repetido não foi tratado")
	}
	if events, err := store.events(ctx, -101, 0); err != nil || len(events) != 3 || events[0].Kind != "Resposta enviada /captcha" {
		t.Fatalf("comando sem alteração deve registrar apenas a resposta: %+v, %v", events, err)
	}
}

func TestEmojiCaptcha(t *testing.T) {
	for _, mode := range []string{captchaGrid, captchaFrequency, captchaMixed} {
		for n := 2; n <= 6; n++ {
			s := captchaSettings{Mode: mode, Choices: n, TimeoutMinutes: 5, ReentryMinutes: 1}
			if problem := s.validate(); problem != "" {
				t.Fatal(problem)
			}
			for range 100 {
				prompt, answer, options := s.challenge()
				lines := strings.Split(prompt, "\n")
				var want string
				switch len(lines) {
				case 4:
					if mode == captchaFrequency {
						t.Fatal(prompt)
					}
					var row, col int
					var side string
					if _, err := fmt.Sscanf(lines[0], "Na %dª linha de cima para baixo, qual é o %dº emoji a partir da %s", &row, &col, &side); err != nil {
						t.Fatal(err)
					}
					if side == "direita?" {
						col = 4 - col
					}
					want = strings.Fields(lines[row])[col-1]
				case 2:
					if mode == captchaGrid {
						t.Fatal(prompt)
					}
					var a, b int
					var unit string
					if _, err := fmt.Sscanf(lines[0], "Escolha o par nesta ordem: primeiro o emoji que aparece %d %s depois o que aparece %d", &a, &unit, &b); err != nil {
						t.Fatal(err)
					}
					counts := map[string]int{}
					for _, icon := range strings.Fields(lines[1]) {
						counts[icon]++
					}
					byCount := map[int]string{}
					for icon, count := range counts {
						byCount[count] = icon
					}
					want = byCount[a] + " " + byCount[b]
				default:
					t.Fatal(prompt)
				}
				if len(options) != n || answer < 0 || answer >= n || options[answer].Label != want {
					t.Fatalf("%s: esperado %q, resposta %d em %v", prompt, want, answer, options)
				}
				seen := map[string]bool{}
				for i, opt := range options {
					if opt.Value != i || seen[opt.Label] {
						t.Fatal(options)
					}
					seen[opt.Label] = true
				}
			}
		}
	}
}
