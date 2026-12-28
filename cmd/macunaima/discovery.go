package main

import (
	"context"
	"net/http"
	"strconv"
	"time"

	"github.com/jackc/pgx/v5"
)

type discoveredGroup struct {
	ID            int64
	Title, Status string
	LastSeen      *time.Time
}

func (member telegramMember) discoveryStatus() string {
	if member.Status == "restricted" && !member.IsMember {
		return "left"
	}
	return member.Status
}

func (s dashboardStore) observeGroup(ctx context.Context, chat telegramChat, status string) error {
	// Messages establish activity, but only Telegram membership data confirms the bot's role.
	_, err := s.db.Exec(ctx, `
		INSERT INTO macunaima_discovered_groups AS d (group_id,title,bot_status,last_seen,check_after)
		VALUES ($1,$2,$3,now(),CASE WHEN $3='' THEN now() ELSE now()+interval '1 day' END)
		ON CONFLICT (group_id) DO UPDATE SET
		title=EXCLUDED.title,last_seen=now(),
		bot_status=CASE WHEN $3<>'' THEN $3 WHEN d.bot_status IN ('left','kicked') THEN '' ELSE d.bot_status END,
		check_after=CASE WHEN $3<>'' OR d.bot_status IN ('left','kicked') THEN EXCLUDED.check_after ELSE d.check_after END`, chat.ID, chat.Title, status)
	return err
}

func (m moderator) refreshDiscoveries(ctx context.Context) {
	for ctx.Err() == nil {
		if m.refreshDiscovery(ctx) {
			pause(ctx, time.Second)
		} else {
			pause(ctx, 10*time.Second)
		}
	}
}

func (m moderator) refreshDiscovery(parent context.Context) bool {
	ctx, cancel := context.WithTimeout(parent, 8*time.Second)
	defer cancel()
	var id int64
	var title string
	var retry time.Time
	// Reserve one check and back off on API errors. A newer membership event supersedes this check.
	err := m.store.db.QueryRow(ctx, `
		UPDATE macunaima_discovered_groups SET check_after=now()+interval '15 minutes'
		WHERE group_id = (
		    SELECT group_id FROM macunaima_unregistered_groups
		    WHERE check_after <= now() AND bot_status NOT IN ('left', 'kicked')
		    ORDER BY check_after, group_id LIMIT 1
		)
		RETURNING group_id,title,check_after`).Scan(&id, &title, &retry)
	if err != nil {
		return false
	}
	member, err := m.chatMember(ctx, id, m.bot.ID)
	if err != nil {
		return true
	}
	status := member.discoveryStatus()
	if title == "" && status != "left" && status != "kicked" {
		var chat telegramChat
		if m.telegram.get(ctx, m.client, m.token, "getChat", chatParams(id), &chat) != nil || chat.ID != id || (chat.Type != "group" && chat.Type != "supergroup") || chat.Title == "" {
			return true
		}
		title = chat.Title
	}
	_, err = m.store.db.Exec(ctx, `
		UPDATE macunaima_discovered_groups SET bot_status=$2,title=CASE WHEN title='' THEN $3 ELSE title END,
		check_after=now()+interval '1 day' WHERE group_id=$1 AND check_after=$4`, id, status, title, retry)
	return err == nil
}

func (d dashboard) discovered(w http.ResponseWriter, r *http.Request) {
	view := dashboardView{DiscoveryPage: true, Saved: r.URL.Query().Get("left") == "1"}
	rows, err := d.store.db.Query(r.Context(), `
		SELECT group_id,title,bot_status,last_seen FROM macunaima_unregistered_groups
		WHERE bot_status NOT IN ('left','kicked') AND title<>''
		ORDER BY last_seen DESC NULLS LAST,lower(title),group_id`)
	if err == nil {
		view.Discoveries, err = pgx.CollectRows(rows, pgx.RowToStructByPos[discoveredGroup])
	}
	if err == nil {
		err = d.store.db.QueryRow(r.Context(), `
		SELECT count(*) FROM macunaima_unregistered_groups
		WHERE title = '' AND bot_status = ''`).Scan(&view.PendingGroups)
	}
	status := http.StatusOK
	if err != nil {
		status = http.StatusServiceUnavailable
		view.Error = "Não foi possível carregar os grupos descobertos."
	}
	d.render(w, r, "", "discovered", status, view)
}

func (d dashboard) leaveGroup(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil || id >= 0 || r.PostForm.Get("confirm") != r.PathValue("id") {
		http.Error(w, "Confirme a saída do grupo.", http.StatusBadRequest)
		return
	}
	ctx := r.Context()
	var allowed bool
	err = d.store.db.QueryRow(ctx, `
		SELECT EXISTS (
		    SELECT FROM macunaima_unregistered_groups
		    WHERE group_id = $1 AND bot_status IN ('member', 'administrator', 'creator', 'restricted')
		)`, id).Scan(&allowed)
	if err != nil {
		http.Error(w, "Falha ao consultar o grupo.", http.StatusServiceUnavailable)
		return
	}
	if !allowed {
		http.Error(w, "Grupo indisponível para saída.", http.StatusConflict)
		return
	}
	var left bool
	if d.telegram.post(ctx, d.client, d.token, "leaveChat", chatParams(id), &left) != nil || !left {
		http.Error(w, "O Telegram não confirmou a saída. Verifique o grupo antes de tentar novamente.", http.StatusBadGateway)
		return
	}
	_, err = d.store.db.Exec(ctx, `
		WITH departed AS (
		    UPDATE macunaima_discovered_groups SET bot_status = 'left', check_after = now() WHERE group_id = $1
		)
		UPDATE macunaima_ban_groups SET eligible=false WHERE group_id=$1`, id)
	if err != nil {
		http.Error(w, "O bot saiu, mas o painel não foi atualizado.", http.StatusServiceUnavailable)
		return
	}
	http.Redirect(w, r, d.basePath+"/discovered?left=1", http.StatusSeeOther)
}
