package main

import (
	"context"
	"encoding/json"
	"fmt"
	"html"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// A chave da Discovery API vai na URL. Nunca registre a URL nem o erro bruto do cliente.
func (m moderator) ticketmasterRole(parent context.Context, msg telegramMessage, place city, day string, now time.Time) roleResult {
	ctx, cancel := context.WithTimeout(parent, 8*time.Second)
	defer cancel()
	date, _ := time.Parse(time.DateOnly, day)
	// Inclua a madrugada UTC seguinte e valide a data local de cada evento.
	params := url.Values{
		"apikey": {m.ticketmasterKey}, "countryCode": {"BR"}, "city": {place.name},
		"startDateTime": {date.Format(time.RFC3339)}, "endDateTime": {date.Add(54 * time.Hour).Format(time.RFC3339)},
		"sort": {"date,asc"}, "size": {"50"},
	}
	fail := func(reason string) roleResult {
		m.recordGroup(parent, msg.Chat.ID, msg.ID, "Falha na consulta /role", "Ticketmaster · "+reason)
		result := roleLinks(place, day, "Não consegui consultar a Ticketmaster agora.")
		result.expires = now.Add(5 * time.Minute)
		return result
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "https://app.ticketmaster.com/discovery/v2/events.json?"+params.Encode(), nil)
	if err != nil {
		return fail("Falha ao preparar consulta.")
	}
	resp, err := m.client.Do(req)
	if err != nil {
		return fail("Falha de conexão.")
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fail(fmt.Sprintf("HTTP %d", resp.StatusCode))
	}
	text, ok := readTicketmaster(resp.Body, place, date)
	if !ok {
		return fail("Resposta inválida.")
	}
	m.recordGroup(parent, msg.Chat.ID, msg.ID, "Consulta /role concluída", fmt.Sprintf("Ticketmaster · %s/%s · %d atrações com fonte.", place.name, place.uf, strings.Count(text, "<a href=")))
	return roleAgenda(place, day, text, now)
}

func readTicketmaster(body io.Reader, c city, date time.Time) (string, bool) {
	var data struct {
		Page     *struct{ TotalElements int }
		Embedded struct {
			Events []struct {
				Name, URL string
				Dates     struct {
					Start struct {
						LocalDate, LocalTime      string
						DateTBD, DateTBA, TimeTBA bool
					}
					Status struct{ Code string }
				}
				Embedded struct {
					Venues []struct {
						Name    string
						City    struct{ Name string }
						State   struct{ StateCode, Name string }
						Country struct{ CountryCode string }
					}
				} `json:"_embedded"`
			}
		} `json:"_embedded"`
	}
	if json.NewDecoder(io.LimitReader(body, 3<<20)).Decode(&data) != nil || data.Page == nil {
		return "", false
	}
	items := map[string]string{}
	seen := map[string]bool{}
	today, tomorrow := date.Format(time.DateOnly), date.AddDate(0, 0, 1).Format(time.DateOnly)
	for _, e := range data.Embedded.Events {
		start := e.Dates.Start
		if start.DateTBD || start.DateTBA || (start.LocalDate != today && start.LocalDate != tomorrow) || e.Name == "" || len(e.Name) > 180 || seen[e.URL] {
			continue
		}
		switch e.Dates.Status.Code {
		case "onsale", "offsale", "rescheduled":
		default:
			continue
		}
		source, err := url.Parse(e.URL)
		if err != nil || source.Scheme != "https" || source.Hostname() == "" || source.User != nil || len(e.URL) > 650 {
			continue
		}
		for _, v := range e.Embedded.Venues {
			uf := v.State.StateCode
			if uf == "" {
				uf = states[locationWords(v.State.Name)]
			}
			if v.Country.CountryCode != "BR" || uf != c.uf || locationWords(v.City.Name) != locationWords(c.name) || v.Name == "" || len(v.Name) > 140 {
				continue
			}
			hour := "Horário a confirmar"
			if t, err := time.Parse("15:04:05", start.LocalTime); err == nil && !start.TimeTBA {
				hour = t.Format("15:04")
			}
			items[start.LocalDate] += fmt.Sprintf("\n\n• <b>%s</b> · %s\n%s · <a href=\"%s\">Fonte</a>", html.EscapeString(e.Name), hour, html.EscapeString(v.Name), html.EscapeString(e.URL))
			seen[e.URL] = true
			break
		}
		if len(seen) == 8 {
			break
		}
	}
	if len(seen) == 0 {
		return noRole, true
	}
	return formatAgenda(fmt.Sprintf("🎭 <b>Rolê · %s/%s</b>", html.EscapeString(c.name), c.uf), date, items), true
}
