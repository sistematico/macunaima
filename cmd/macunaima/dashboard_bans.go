package main

import (
	"net/http"
	"strconv"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

type dashboardBan struct {
	GroupID, UserID int64
	GroupTitle      string
	Reason          string
	Until           *time.Time
	Global          bool
}

type dashboardBanSync struct {
	GroupID, UserID int64
	Error           string
}

func (d dashboard) bans(w http.ResponseWriter, r *http.Request) {
	d.showBans(w, r, http.StatusOK, "")
}

func (d dashboard) showBans(w http.ResponseWriter, r *http.Request, status int, message string) {
	view := dashboardView{Error: message, BanPage: true, BanChanged: r.URL.Query().Get("changed") == "1"}
	ctx := r.Context()
	rows, err := d.store.db.Query(ctx, `
		SELECT b.group_id, b.user_id, g.title, b.reason, to_timestamp(NULLIF(b.until_date, 0)), b.is_global
		FROM macunaima_bans b JOIN macunaima_groups g ON g.id = b.group_id
		WHERE b.until_date = 0 OR b.until_date > extract(epoch FROM now())
		ORDER BY b.is_global DESC, lower(g.title), b.group_id, b.user_id`)
	if err == nil {
		view.Bans, err = pgx.CollectRows(rows, func(row pgx.CollectableRow) (dashboardBan, error) {
			var ban dashboardBan
			err := row.Scan(&ban.GroupID, &ban.UserID, &ban.GroupTitle, &ban.Reason, &ban.Until, &ban.Global)
			return ban, err
		})
	}
	if err == nil {
		rows, err = d.store.db.Query(ctx, `
			SELECT group_id, user_id, error FROM macunaima_ban_pending
			ORDER BY error = '', group_id, user_id LIMIT 50`)
		if err == nil {
			view.BanSync, err = pgx.CollectRows(rows, func(row pgx.CollectableRow) (dashboardBanSync, error) {
				var sync dashboardBanSync
				err := row.Scan(&sync.GroupID, &sync.UserID, &sync.Error)
				return sync, err
			})
		}
	}
	if err != nil {
		view.Error, status = "Não foi possível carregar os banimentos. Tente novamente.", http.StatusServiceUnavailable
	}
	d.render(w, r, "", "bans", status, view)
}

func (d dashboard) changeBan(w http.ResponseWriter, r *http.Request) {
	groupID, groupErr := strconv.ParseInt(r.PathValue("group"), 10, 64)
	userID, userErr := strconv.ParseInt(r.PathValue("user"), 10, 64)
	action := r.PostForm.Get("action")
	if groupErr != nil || userErr != nil || groupID >= 0 || userID <= 0 {
		http.NotFound(w, r)
		return
	}
	var title string
	switch action {
	case "revoke":
		title = "Revogação de banimento solicitada"
	case "global", "local":
		title = "Banimento alterado para " + action
	default:
		http.Error(w, "Ação inválida.", http.StatusBadRequest)
		return
	}

	ctx := r.Context()
	ok := false
	m := moderator{store: d.store}
	err := m.withBanUser(ctx, userID, func(conn *pgxpool.Conn) error {
		return conn.QueryRow(ctx, `
			WITH revoked AS (
				DELETE FROM macunaima_bans
				WHERE group_id = $1 AND user_id = $2 AND $3::boolean
				  AND (until_date = 0 OR until_date > extract(epoch FROM now()))
				RETURNING group_id
			), changed_scope AS (
				UPDATE macunaima_bans SET is_global = $4
				WHERE group_id = $1 AND user_id = $2 AND NOT $3 AND is_global <> $4
				  AND (until_date = 0 OR until_date > extract(epoch FROM now()))
				RETURNING group_id
			), changed AS (
				SELECT group_id FROM revoked UNION ALL SELECT group_id FROM changed_scope
			), audited AS (
				INSERT INTO macunaima_group_events (group_id, kind, detail, channel_id)
				SELECT g.id, $5, 'Usuário ' || $2::text, g.log_channel_id
				FROM changed c JOIN macunaima_groups g ON g.id = c.group_id
			)
			SELECT EXISTS (SELECT 1 FROM changed)`, groupID, userID, action == "revoke", action == "global", title).Scan(&ok)
	})
	if err != nil {
		d.showBans(w, r, http.StatusServiceUnavailable, "Não foi possível alterar o banimento. Tente novamente.")
		return
	}
	if !ok {
		d.showBans(w, r, http.StatusConflict, "Este banimento já foi alterado, revogado ou expirou.")
		return
	}
	http.Redirect(w, r, d.basePath+"/bans?changed=1", http.StatusSeeOther)
}
