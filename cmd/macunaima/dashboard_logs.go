package main

import (
	"context"
	"errors"
	"math"
	"net/http"
	"strconv"

	"github.com/jackc/pgx/v5"
)

const dashboardLogPageSize = 20

type dashboardEvent struct {
	ID             int64
	GroupID        int64
	GroupTitle     string
	RemovedContent string
	groupEvent
}

func (d dashboard) logs(w http.ResponseWriter, r *http.Request) {
	view := dashboardView{LogsURL: d.basePath + "/logs"}
	var err error
	if rawID := r.PathValue("id"); rawID != "" {
		id, parseErr := strconv.ParseInt(rawID, 10, 64)
		if parseErr != nil || id >= 0 {
			http.NotFound(w, r)
			return
		}
		view.LogsURL = d.basePath + "/groups/" + strconv.FormatInt(id, 10) + "/logs"
		view.Group, err = d.store.settings(r.Context(), id)
		if errors.Is(err, pgx.ErrNoRows) {
			http.NotFound(w, r)
			return
		}
		view.Group.ID = id
	}

	if rawCursor := r.URL.Query().Get("cursor"); rawCursor != "" {
		var parseErr error
		view.LogCursor, parseErr = strconv.ParseInt(rawCursor, 10, 64)
		if parseErr != nil || view.LogCursor <= 0 {
			http.Error(w, "Cursor de logs inválido.", http.StatusBadRequest)
			return
		}
	}
	if err == nil {
		view.Events, err = d.store.events(r.Context(), view.Group.ID, view.LogCursor)
	}
	status := http.StatusOK
	if err != nil {
		view.Error, status = "Não foi possível carregar os logs. Tente novamente.", http.StatusServiceUnavailable
	}
	if len(view.Events) > dashboardLogPageSize {
		view.OlderEvents = view.Events[dashboardLogPageSize].ID
		view.Events = view.Events[:dashboardLogPageSize]
	}
	d.render(w, r, "", "logs", status, view)
}

func (s dashboardStore) events(ctx context.Context, groupID, cursor int64) ([]dashboardEvent, error) {
	if cursor == 0 {
		cursor = math.MaxInt64
	}
	query := `
		SELECT e.id, e.group_id, g.title, e.kind, e.detail, COALESCE(e.message_id, 0),
		       COALESCE(e.channel_id, 0), e.delivered_at IS NOT NULL, e.delivery_error, e.created_at,
		       CASE WHEN e.group_id = $3 THEN e.removed_content ELSE '' END
		FROM macunaima_group_events e JOIN macunaima_groups g ON g.id = e.group_id
		WHERE e.id <= $1`
	if groupID != 0 {
		query += " AND e.group_id = $3"
	}
	rows, err := s.db.Query(ctx, query+" ORDER BY e.id DESC LIMIT $2", cursor, dashboardLogPageSize+1, groupID)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(row pgx.CollectableRow) (dashboardEvent, error) {
		var event dashboardEvent
		err := row.Scan(&event.ID, &event.GroupID, &event.GroupTitle, &event.Kind, &event.Detail,
			&event.MessageID, &event.ChannelID, &event.Delivered, &event.DeliveryError, &event.CreatedAt, &event.RemovedContent)
		return event, err
	})
}
