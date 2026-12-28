package main

import (
	"context"
	"html"
	"log"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"
)

type welcomeSettings struct {
	Enabled bool
	Text    string
	Amount  int
	Unit    string
}

func readWelcome(form url.Values, previous welcomeSettings) (welcomeSettings, string) {
	if !form.Has("welcome_text") {
		return previous, ""
	}
	w := welcomeSettings{Enabled: form.Get("welcome_enabled") == "on", Text: strings.ReplaceAll(form.Get("welcome_text"), "\r\n", "\n"), Unit: form.Get("welcome_unit")}
	if utf8.RuneCountInString(w.Text) > 4096 || w.Enabled && strings.TrimSpace(w.Text) == "" {
		return w, "Escreva uma mensagem de boas-vindas com até 4.096 caracteres."
	}
	if w.Unit != "" {
		n, err := strconv.Atoi(form.Get("welcome_amount"))
		w.Amount = n
		factor := durationUnitMinutes(w.Unit)
		if err != nil || factor == 0 || n < 1 || n > 2879/factor {
			return w, "Escolha um prazo de 1 a 2.879 minutos, 1 a 47 horas ou 1 dia para apagar as boas-vindas."
		}
	}
	return w, ""
}

// Translate only the supported Markdown spans. Everything else stays literal.
var markdownSpan = regexp.MustCompile("\\*\\*[^*\\n]+\\*\\*|\\b_[^_\\n]+_\\b|~~[^~\\n]+~~|\x60[^\x60\\n]+\x60|\\[[^\\]\\n]+\\]\\(https?://[^\\s()]+\\)")

func markdownHTML(text string) string {
	return renderMarkdown(text, html.EscapeString, html.EscapeString)
}

// welcomeHTML preenche os marcadores depois de interpretar o Markdown, para que nomes não virem formatação.
// Código e links recebem só texto, pois não aceitam a menção. Endereços de links ficam como foram escritos.
func welcomeHTML(text, groupTitle string, user telegramUser) string {
	name := strings.TrimSpace(user.FirstName)
	if name == "" {
		name = "participante"
	}
	mention := `<a href="tg://user?id=` + strconv.FormatInt(user.ID, 10) + `">` + html.EscapeString(name) + "</a>"
	username, usernameHTML := name, mention
	if user.Username != "" {
		username = "@" + user.Username
		usernameHTML = html.EscapeString(username)
	}
	plain := strings.NewReplacer("{nome}", html.EscapeString(name), "{usuario}", html.EscapeString(username), "{grupo}", html.EscapeString(groupTitle))
	rich := strings.NewReplacer("{nome}", mention, "{usuario}", usernameHTML, "{grupo}", html.EscapeString(groupTitle))
	return renderMarkdown(text,
		func(s string) string { return rich.Replace(html.EscapeString(s)) },
		func(s string) string { return plain.Replace(html.EscapeString(s)) })
}

func renderMarkdown(text string, rich, plain func(string) string) string {
	var b strings.Builder
	last := 0
	for _, span := range markdownSpan.FindAllStringIndex(text, -1) {
		b.WriteString(rich(text[last:span[0]]))
		token := text[span[0]:span[1]]
		last = span[1]
		tag, width, fill := "i", 1, rich
		switch token[0] {
		case '*':
			tag, width = "b", 2
		case '~':
			tag, width = "s", 2
		case '\x60':
			tag, fill = "code", plain
		case '[':
			label, link, _ := strings.Cut(token[1:len(token)-1], "](")
			u, err := url.Parse(link)
			if err != nil || u.Hostname() == "" {
				b.WriteString(html.EscapeString(token))
				continue
			}
			b.WriteString(`<a href="` + html.EscapeString(link) + `">` + plain(label) + "</a>")
			continue
		}
		b.WriteString("<" + tag + ">" + fill(token[width:len(token)-width]) + "</" + tag + ">")
	}
	b.WriteString(rich(text[last:]))
	return b.String()
}

func previewMarkdown(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	text := r.PostForm.Get("welcome_text")
	if strings.TrimSpace(text) == "" {
		text = "Digite uma mensagem para ver a prévia."
	}
	body := markdownHTML(text)
	if r.PostForm.Get("placeholders") == "on" {
		body = welcomeHTML(text, "Nome do grupo", telegramUser{FirstName: "Maria", Username: "maria"})
	}
	_, _ = w.Write([]byte(body))
}

func (m moderator) sendWelcome(ctx context.Context, group dashboardGroup, user telegramUser, who string) {
	w := group.Welcome
	if !w.Enabled || strings.TrimSpace(w.Text) == "" {
		return
	}
	params := chatParams(group.ID)
	params.Set("parse_mode", "HTML")
	params.Set("link_preview_options", `{"is_disabled":true}`)
	id, err := m.postMessage(ctx, params, welcomeHTML(w.Text, group.Title, user))
	if err != nil {
		m.record(ctx, group, 0, "Falha ao enviar boas-vindas", who+": "+err.Error())
		return
	}
	m.record(ctx, group, id, "Boas-vindas enviadas", who)
	if w.Unit == "" {
		return
	}
	_, err = m.store.db.Exec(ctx, `
        INSERT INTO macunaima_welcome_deletions (group_id, message_id, delete_at)
        VALUES ($1, $2, now() + $3::integer * interval '1 minute')`, group.ID, id, w.Amount*durationUnitMinutes(w.Unit))
	if err != nil {
		m.record(ctx, group, id, "Falha ao agendar remoção das boas-vindas", "")
	} else {
		m.record(ctx, group, id, "Remoção de boas-vindas agendada", "Prazo em minutos: "+strconv.Itoa(w.Amount*durationUnitMinutes(w.Unit)))
	}
}

func (m moderator) deleteDueWelcomes(ctx context.Context) {
	rows, err := m.store.db.Query(ctx, `
        WITH expired AS (
            DELETE FROM macunaima_welcome_deletions WHERE expires_at <= now()
        ), due AS (
            SELECT group_id, message_id FROM macunaima_welcome_deletions
            WHERE delete_at <= now() AND expires_at > now()
            ORDER BY delete_at LIMIT 30 FOR UPDATE SKIP LOCKED
        )
        UPDATE macunaima_welcome_deletions d
        SET delete_at = now() + least(30 * (1 << least(attempts, 6)), 1800) * interval '1 second',
            attempts = attempts + 1
        FROM due WHERE d.group_id = due.group_id AND d.message_id = due.message_id
        RETURNING d.group_id, d.message_id`)
	if err != nil {
		if ctx.Err() == nil {
			log.Print("Falha ao consultar remoções de boas-vindas")
		}
		return
	}
	type removal struct{ Group, Message int64 }
	pending, err := pgx.CollectRows(rows, pgx.RowToStructByPos[removal])
	if err != nil {
		log.Print("Falha ao ler remoções de boas-vindas")
		return
	}
	for _, item := range pending {
		if ctx.Err() != nil {
			return
		}
		if err := m.deleteTelegramMessage(ctx, item.Group, item.Message); err != nil {
			m.recordGroup(ctx, item.Group, item.Message, "Falha ao remover boas-vindas", err.Error())
			continue
		}
		m.recordGroup(ctx, item.Group, item.Message, "Boas-vindas removidas", "Prazo encerrado.")
		if _, err := m.store.db.Exec(ctx, "DELETE FROM macunaima_welcome_deletions WHERE group_id=$1 AND message_id=$2", item.Group, item.Message); err != nil {
			m.recordGroup(ctx, item.Group, item.Message, "Falha ao concluir remoção de boas-vindas", "Agendamento não removido.")
		}
	}
}
