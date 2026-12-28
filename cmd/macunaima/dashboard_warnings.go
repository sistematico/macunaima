package main

import (
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"time"

	"github.com/jackc/pgx/v5"
)

type dashboardWarning struct {
	ID, GroupID, UserID int64
	GroupKey            string
	GroupTitle          string
	UserName            string
	Reason              string
	Count, Limit        int
	CreatedAt           time.Time
}

func (d dashboard) warnings(w http.ResponseWriter, r *http.Request) {
	d.showWarnings(w, r, http.StatusOK, "")
}

func (d dashboard) showWarnings(w http.ResponseWriter, r *http.Request, status int, message string) {
	view := dashboardView{Error: message, WarningPage: true, WarningChanged: r.URL.Query().Get("changed") == "1"}
	rows, err := d.store.db.Query(r.Context(), `
		SELECT w.id, w.group_id, w.user_id, g.title, g.group_key, w.user_name, w.reason, w.created_at,
		       count(*) OVER (PARTITION BY w.group_id, w.user_id), g.warning_limit
		FROM macunaima_member_warnings w JOIN macunaima_dashboard_groups g ON g.id = w.group_id
		ORDER BY lower(g.title), w.group_id, w.user_id, w.id
		LIMIT 500`)
	if err == nil {
		view.Warnings, err = pgx.CollectRows(rows, func(row pgx.CollectableRow) (dashboardWarning, error) {
			var warning dashboardWarning
			err := row.Scan(&warning.ID, &warning.GroupID, &warning.UserID, &warning.GroupTitle, &warning.GroupKey, &warning.UserName,
				&warning.Reason, &warning.CreatedAt, &warning.Count, &warning.Limit)
			return warning, err
		})
	}
	if err != nil {
		view.Error, status = "Não foi possível carregar os avisos. Tente novamente.", http.StatusServiceUnavailable
	}
	d.render(w, r, "", "warnings", status, view)
}

func (d dashboard) removeWarning(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil || id <= 0 {
		http.NotFound(w, r)
		return
	}
	ctx := r.Context()
	removed, err := d.store.removeWarning(ctx, 0, id)
	if errors.Is(err, pgx.ErrNoRows) {
		d.showWarnings(w, r, http.StatusConflict, "Este aviso já foi removido ou levou a uma punição.")
		return
	}
	if err != nil {
		d.showWarnings(w, r, http.StatusServiceUnavailable, "Não foi possível remover o aviso. Tente novamente.")
		return
	}
	m := moderator{store: d.store, client: d.client, token: d.token, telegram: d.telegram}
	if group, err := d.store.settings(ctx, removed.GroupID); err == nil {
		m.record(ctx, group, removed.NoticeID, "Aviso removido", fmt.Sprintf("Usuário %s · %s · pelo painel · restam %d de %d",
			auditMember(removed.UserName, removed.UserID), removed.Reason, removed.Remaining, max(1, group.WarningLimit)))
		m.finishWarningNotice(ctx, group, removed, "pelo painel")
	}
	http.Redirect(w, r, d.basePath+"/warnings?changed=1", http.StatusSeeOther)
}
