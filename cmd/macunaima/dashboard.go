package main

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"embed"
	"errors"
	"fmt"
	"html/template"
	"log"
	"net"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode/utf16"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"
)

//go:embed dashboard/*.html dashboard/static/*
var dashboardFiles embed.FS

var dashboardTemplates = template.Must(template.New("").Funcs(template.FuncMap{
	"auditTitle": auditTitle,
	"joinLines":  func(lines []string) string { return strings.Join(lines, "\n") },
	"maxCaptchaQuestions": func() int {
		return maxCaptchaQuestions
	},
	"punishmentField": func(name, label string, value punishment) dashboardPunishmentField {
		return dashboardPunishmentField{Name: name, Label: label, punishment: value}
	},
}).ParseFS(dashboardFiles, "dashboard/*.html"))
var dashboardPathPattern = regexp.MustCompile(`^(/[A-Za-z0-9_-]+)*$`)
var telegramUsernamePattern = regexp.MustCompile(`^@[A-Za-z0-9_]{1,32}$`)

type dashboardPunishmentField struct {
	Name  string
	Label string
	punishment
}

func (f dashboardPunishmentField) Quantity() int {
	return f.Minutes / max(1, durationUnitMinutes(f.Unit))
}

type dashboard struct {
	store        dashboardStore
	bot          telegramBot
	client       *http.Client
	token        string
	telegram     telegramEndpoint
	csrf         string
	basePath     string
	spamReady    bool
	ticketmaster bool
}

type dashboardView struct {
	Ticketmaster     bool
	PendingGroups    int64
	BotName          string
	BasePath         string
	CSRF             string
	Search           string
	ChatID           string
	Group            dashboardGroup
	Events           []dashboardEvent
	OlderEvents      int64
	LogCursor        int64
	LogsURL          string
	Error            string
	RegisterError    string
	Saved            bool
	MessageSent      bool
	ChannelInput     string
	DefaultChannelID int64
	SpamReady        bool
	DiscoveryPage    bool
	Discoveries      []discoveredGroup
	BanPage          bool
	HelpPage         bool
	BanChanged       bool
	Bans             []dashboardBan
	BanSync          []dashboardBanSync
	WarningPage      bool
	WarningChanged   bool
	Warnings         []dashboardWarning
	dashboardGroups
}

func runDashboard(ctx context.Context, addr string, service moderator) error {
	password := os.Getenv("DASHBOARD_PASSWORD")
	if password == "" {
		return errors.New("defina DASHBOARD_PASSWORD para habilitar o painel")
	}
	username := strings.TrimSpace(os.Getenv("DASHBOARD_USER"))
	if username == "" {
		username = "admin"
	}
	basePath := strings.TrimRight(strings.TrimSpace(os.Getenv("DASHBOARD_BASE_PATH")), "/")
	if !dashboardPathPattern.MatchString(basePath) {
		return errors.New("DASHBOARD_BASE_PATH deve conter segmentos separados por barras, como /macunaima")
	}

	panel := dashboard{store: service.store, bot: service.bot, client: service.client, token: service.token, telegram: service.telegram,
		csrf: rand.Text(), basePath: basePath, spamReady: service.geminiKey != "", ticketmaster: service.ticketmasterKey != ""}
	server := &http.Server{
		Handler: panel.handler(username, password), ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout: 10 * time.Second, WriteTimeout: 20 * time.Second, IdleTimeout: 60 * time.Second,
	}
	listener, err := net.Listen("tcp", addr)
	if err != nil {
		return fmt.Errorf("falha ao abrir a porta do painel: %w", err)
	}
	defer listener.Close()
	result := make(chan error, 1)
	go func() { result <- server.Serve(listener) }()
	defer server.Close()

	log.Printf("Painel disponível em %s", listener.Addr())
	if err := notifyReady(); err != nil {
		return fmt.Errorf("falha ao sinalizar prontidão ao systemd: %w", err)
	}
	select {
	case err := <-result:
		return err
	case <-ctx.Done():
		shutdown, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		return server.Shutdown(shutdown)
	}
}

func (d dashboard) handler(username, password string) http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /{$}", d.overview)
	mux.HandleFunc("POST /groups", d.register)
	mux.HandleFunc("POST /groups/{id}/preview", previewMarkdown)
	mux.HandleFunc("GET /groups/{id}", d.group)
	mux.HandleFunc("POST /groups/{id}", d.save)
	mux.HandleFunc("POST /groups/{id}/messages", d.sendGroupMessage)
	mux.HandleFunc("GET /groups/{id}/logs", d.logs)
	mux.HandleFunc("GET /logs", d.logs)
	mux.HandleFunc("GET /help", func(w http.ResponseWriter, r *http.Request) {
		d.render(w, r, "", "help", http.StatusOK, dashboardView{HelpPage: true, Ticketmaster: d.ticketmaster})
	})
	mux.HandleFunc("GET /discovered", d.discovered)
	mux.HandleFunc("POST /discovered/{id}/leave", d.leaveGroup)
	mux.HandleFunc("GET /bans", d.bans)
	mux.HandleFunc("POST /bans/{group}/{user}", d.changeBan)
	mux.HandleFunc("GET /warnings", d.warnings)
	mux.HandleFunc("POST /warnings/{id}/remove", d.removeWarning)
	mux.HandleFunc("GET /static/panel.css", dashboardAsset("dashboard/static/panel.css"))
	mux.HandleFunc("GET /static/captcha.js", dashboardAsset("dashboard/static/captcha.js"))
	mux.HandleFunc("GET /static/emoji.js", dashboardAsset("dashboard/static/emoji.js"))
	mux.HandleFunc("GET /static/welcome.js", dashboardAsset("dashboard/static/welcome.js"))
	mux.HandleFunc("GET /static/message.js", dashboardAsset("dashboard/static/message.js"))
	mux.HandleFunc("GET /static/htmx-4.0.2.min.js", dashboardAsset("dashboard/static/htmx-4.0.2.min.js"))
	mux.HandleFunc("GET /static/macunaima.jpg", dashboardAsset("dashboard/static/macunaima-640x360.jpg"))

	expectedUser, expectedPassword := sha256.Sum256([]byte(username)), sha256.Sum256([]byte(password))
	var authenticated http.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("Content-Security-Policy", "default-src 'self'; base-uri 'none'; frame-ancestors 'none'; form-action 'self'")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		user, pass, ok := r.BasicAuth()
		userHash, passHash := sha256.Sum256([]byte(user)), sha256.Sum256([]byte(pass))
		if subtle.ConstantTimeCompare(userHash[:], expectedUser[:])&
			subtle.ConstantTimeCompare(passHash[:], expectedPassword[:]) != 1 || !ok {
			w.Header().Set("WWW-Authenticate", `Basic realm="Macunaima", charset="UTF-8"`)
			http.Error(w, "Autenticação necessária.", http.StatusUnauthorized)
			return
		}

		if r.Method == http.MethodPost {
			limit := int64(4096)
			if strings.HasPrefix(r.URL.Path, "/groups/") {
				limit = 128 << 10
			}
			r.Body = http.MaxBytesReader(w, r.Body, limit)
			if err := r.ParseForm(); err != nil {
				http.Error(w, "Formulário inválido.", http.StatusBadRequest)
				return
			}
			if subtle.ConstantTimeCompare([]byte(r.PostForm.Get("csrf")), []byte(d.csrf)) != 1 {
				http.Error(w, "Sessão expirada. Recarregue a página e tente novamente.", http.StatusForbidden)
				return
			}
		}
		ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
		defer cancel()
		mux.ServeHTTP(w, r.WithContext(ctx))
	})
	if d.basePath == "" {
		return authenticated
	}
	parent := http.NewServeMux()
	parent.HandleFunc(d.basePath, func(w http.ResponseWriter, r *http.Request) {
		target := url.URL{Path: d.basePath + "/", RawQuery: r.URL.RawQuery}
		http.Redirect(w, r, target.String(), http.StatusPermanentRedirect)
	})
	parent.Handle(d.basePath+"/", http.StripPrefix(d.basePath, authenticated))
	return parent
}

func dashboardAsset(path string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		http.ServeFileFS(w, r, dashboardFiles, path)
	}
}

func (d dashboard) render(w http.ResponseWriter, r *http.Request, fragment, page string, status int, view dashboardView) {
	var html bytes.Buffer
	view.BotName, view.CSRF, view.BasePath = d.bot.Username, d.csrf, d.basePath
	view.SpamReady = d.spamReady
	view.DefaultChannelID = defaultLogChannelID
	name := page
	if r.Header.Get("HX-Request") == "true" && fragment != "" {
		name = fragment
	}
	if err := dashboardTemplates.ExecuteTemplate(&html, name, view); err != nil {
		log.Print("falha ao renderizar o painel: ", err)
		http.Error(w, "Falha ao mostrar o painel.", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Vary", "HX-Request")
	w.WriteHeader(status)
	_, _ = html.WriteTo(w)
}

func (d dashboard) overview(w http.ResponseWriter, r *http.Request) {
	search := strings.TrimSpace(r.URL.Query().Get("q"))
	if len(search) > 512 {
		http.Error(w, "Busca muito longa.", http.StatusBadRequest)
		return
	}
	result, err := d.store.list(r.Context(), search)
	if err != nil {
		d.render(w, r, "groups", "overview", http.StatusServiceUnavailable, dashboardView{
			Search: search, Error: "Não foi possível carregar os grupos. Tente novamente.",
		})
		return
	}
	d.render(w, r, "groups", "overview", http.StatusOK, dashboardView{Search: search, dashboardGroups: result})
}

func (d dashboard) register(w http.ResponseWriter, r *http.Request) {
	chatID := strings.TrimSpace(r.PostForm.Get("chat_id"))
	id, err := strconv.ParseInt(chatID, 10, 64)
	message := "Informe o ID negativo do grupo ou o nome de usuário no formato @meugrupo."
	status := http.StatusUnprocessableEntity
	if (err == nil && id < 0) || telegramUsernamePattern.MatchString(chatID) {
		var group dashboardGroup
		group, message = d.telegramGroup(r.Context(), chatID, id)
		if group.ID < 0 {
			id = group.ID
		}
		if message == "" {
			if err := d.store.register(r.Context(), group); err == nil {
				key := strconv.FormatInt(id, 10)
				if group.Username != "" {
					if _, resolved, err := d.store.groupRoute(r.Context(), key); err == nil {
						key = resolved
					}
				}
				location := d.basePath + "/groups/" + key
				if r.Header.Get("HX-Request") == "true" {
					w.Header().Set("HX-Redirect", location)
					w.WriteHeader(http.StatusOK)
				} else {
					http.Redirect(w, r, location, http.StatusSeeOther)
				}
				return
			}
			status = http.StatusServiceUnavailable
			message = "Não foi possível salvar o grupo. Tente novamente."
		}
		if id < 0 {
			if existing, err := d.store.settings(r.Context(), id); err == nil {
				d.auditFailure(r.Context(), existing, "Falha no cadastro", message)
			} else {
				log.Printf("grupo=%d falha no cadastro: %s", id, message)
			}
		}
	}

	view := dashboardView{ChatID: chatID, RegisterError: message}
	if r.Header.Get("HX-Request") != "true" {
		view.dashboardGroups, _ = d.store.list(r.Context(), "")
	}
	d.render(w, r, "register", "overview", status, view)
}

func (d dashboard) telegramGroup(parent context.Context, reference string, expectedID int64) (dashboardGroup, string) {
	ctx, cancel := context.WithTimeout(parent, 8*time.Second)
	defer cancel()

	params := url.Values{"chat_id": {reference}}
	if expectedID < 0 {
		params.Set("chat_id", strconv.FormatInt(expectedID, 10))
	}
	var chat struct {
		ID       int64  `json:"id"`
		Title    string `json:"title"`
		Username string `json:"username"`
		Type     string `json:"type"`
	}
	if err := d.telegram.get(ctx, d.client, d.token, "getChat", params, &chat); err != nil {
		return dashboardGroup{}, "O Telegram não retornou o grupo. Confira o ID ou o @nome de usuário e se o bot foi adicionado."
	}
	if chat.ID >= 0 || (expectedID < 0 && chat.ID != expectedID) || chat.Title == "" ||
		(chat.Type != "group" && chat.Type != "supergroup") {
		return dashboardGroup{}, "Use o ID ou o @nome de usuário de um grupo ou supergrupo do Telegram."
	}
	group := dashboardGroup{ID: chat.ID, Title: chat.Title, Username: groupUsername(chat.Username)}
	params.Set("chat_id", strconv.FormatInt(group.ID, 10))
	params.Set("user_id", strconv.FormatInt(d.bot.ID, 10))
	var member struct {
		Status string `json:"status"`
	}
	if err := d.telegram.get(ctx, d.client, d.token, "getChatMember", params, &member); err != nil {
		return group, "Não foi possível verificar o bot no grupo. Tente novamente."
	}
	if member.Status != "administrator" && member.Status != "creator" {
		return group, "Promova o bot a administrador do grupo antes de cadastrar."
	}
	return group, ""
}

func (d dashboard) group(w http.ResponseWriter, r *http.Request) {
	d.showGroup(w, r, nil)
}

func (d dashboard) save(w http.ResponseWriter, r *http.Request) {
	limit, err := strconv.Atoi(r.PostForm.Get("warning_limit"))
	settings := groupSettings{
		SpamEnabled: r.PostForm.Get("spam") == "on", InspectLinks: r.PostForm.Get("links") == "on",
		NudityEnabled:     r.PostForm.Get("nudity") == "on",
		MediaDebugEnabled: r.PostForm.Get("media_debug") == "on",
		CaptchaEnabled:    r.PostForm.Get("captcha") == "on", WarningLimit: limit,
	}
	if value := r.PostForm.Get("avatar_limit"); value != "" {
		n, parseErr := strconv.Atoi(value)
		if parseErr != nil {
			n = -1
		}
		settings.AvatarLimit = n
	}
	if err != nil {
		settings.WarningLimit = 0
	}
	d.showGroup(w, r, &settings)
}

func (d dashboard) showGroup(w http.ResponseWriter, r *http.Request, settings *groupSettings) {
	group, err, handled := d.routeGroup(w, r, "")
	if handled {
		return
	}
	id, key := group.ID, group.Key
	if errors.Is(err, pgx.ErrNoRows) {
		http.NotFound(w, r)
		return
	}
	view := dashboardView{Group: group, MessageSent: r.URL.Query().Get("sent") == "1"}
	if group.LogChannelID != 0 && group.LogChannelID != defaultLogChannelID {
		view.ChannelInput = strconv.FormatInt(group.LogChannelID, 10)
	}
	status := http.StatusOK
	switch {
	case err != nil:
		view.Error, status = "Não foi possível carregar o grupo. Tente novamente.", http.StatusServiceUnavailable
		if group.ID != 0 {
			d.auditFailure(r.Context(), group, "Falha ao carregar o painel do grupo", view.Error)
		} else {
			log.Printf("grupo=%d falha ao carregar o painel do grupo", id)
		}
	case settings == nil:
	default:
		view.ChannelInput = strings.TrimSpace(r.PostForm.Get("log_channel_id"))
		settings.SpamPunishment = readPunishment(r.PostForm, "spam", group.SpamPunishment)
		settings.NudityPunishment = readPunishment(r.PostForm, "nudity", group.NudityPunishment)
		settings.Captcha, view.Error = readCaptchaSettings(r.PostForm, group.Captcha)
		settings.Rules = group.Rules
		if r.PostForm.Has("rules") {
			settings.Rules = strings.TrimSpace(strings.ReplaceAll(r.PostForm.Get("rules"), "\r\n", "\n"))
		}
		var welcomeError string
		settings.Welcome, welcomeError = readWelcome(r.PostForm, group.Welcome)
		if view.Error == "" {
			view.Error = welcomeError
		}
		if view.Error == "" {
			view.Error = d.validateGroupSettings(r.Context(), group, settings, view.ChannelInput)
		}
		view.Group.groupSettings = *settings
		switch {
		case view.Error != "":
			status = http.StatusUnprocessableEntity
		default:
			if err := d.store.save(r.Context(), id, *settings); err != nil {
				view.Error, status = "Não foi possível salvar as preferências. Tente novamente.", http.StatusServiceUnavailable
			} else if r.Header.Get("HX-Request") != "true" {
				http.Redirect(w, r, d.basePath+"/groups/"+key+"?saved=1", http.StatusSeeOther)
				return
			} else {
				group, err := d.store.settings(r.Context(), id)
				view.Saved = true
				if err == nil {
					group.Key = key
					view.Group = group
				}
			}
		}
		if view.Error != "" {
			d.auditFailure(r.Context(), group, "Falha ao atualizar preferências", view.Error)
		}
	}
	if settings == nil && err == nil && r.URL.Query().Get("saved") == "1" {
		view.Saved = true
	}
	d.render(w, r, "group", "detail", status, view)
}

func (d dashboard) auditFailure(ctx context.Context, group dashboardGroup, kind, detail string) {
	audit := moderator{store: d.store, client: d.client, token: d.token, telegram: d.telegram}
	audit.record(ctx, group, 0, kind, detail)
}

func readPunishment(form url.Values, name string, previous punishment) punishment {
	if !form.Has(name+"_action") && !form.Has(name+"_minutes") && !form.Has(name+"_duration") {
		return previous
	}
	action, err := strconv.Atoi(form.Get(name + "_action"))
	if err != nil {
		action = -1
	}
	if !form.Has(name + "_duration") {
		minutes, _ := strconv.Atoi(form.Get(name + "_minutes"))
		return punishment{Action: punishmentAction(action), Minutes: minutes}
	}
	selected := punishmentAction(action)
	if selected == banMember && form.Get(name+"_permanent") == "on" {
		selected = banMemberPermanently
	}
	if selected != muteMember && selected != banMember {
		previous.Action = selected
		return previous
	}
	unit := form.Get(name + "_unit")
	multiplier := durationUnitMinutes(unit)
	quantity, err := strconv.Atoi(form.Get(name + "_duration"))
	if err != nil || unit == "" || multiplier == 0 || quantity < 1 || quantity > maxPunishmentMinutes/multiplier {
		return punishment{Action: selected, Unit: unit}
	}
	return punishment{Action: selected, Minutes: quantity * multiplier, Unit: unit}
}

func readCaptchaSettings(form url.Values, settings captchaSettings) (captchaSettings, string) {
	for _, field := range []struct {
		name  string
		value *int
	}{
		{"captcha_timeout_minutes", &settings.TimeoutMinutes},
		{"captcha_choices", &settings.Choices},
		{"captcha_reentry_minutes", &settings.ReentryMinutes},
	} {
		if form.Has(field.name) {
			*field.value, _ = strconv.Atoi(form.Get(field.name))
		}
	}
	if form.Has("captcha_mode") {
		settings.Mode = form.Get("captcha_mode")
	}
	if !form.Has("captcha_questions_present") {
		return settings, ""
	}
	prompts := form["captcha_question"]
	correct := form["captcha_correct"]
	wrong := form["captcha_wrong"]
	if len(prompts) != len(correct) || len(prompts) != len(wrong) {
		return settings, "Confira os campos das perguntas do captcha."
	}
	settings.Questions = nil
	for i, prompt := range prompts[:min(len(prompts), maxCaptchaQuestions)] {
		question := captchaQuestion{
			Prompt:  strings.TrimSpace(prompt),
			Correct: captchaAnswerLines(correct[i]),
			Wrong:   captchaAnswerLines(wrong[i]),
		}
		if question.Prompt != "" || len(question.Correct) != 0 || len(question.Wrong) != 0 {
			settings.Questions = append(settings.Questions, question)
		}
	}
	if len(prompts) > maxCaptchaQuestions {
		return settings, fmt.Sprintf("Cadastre até %d perguntas para o captcha.", maxCaptchaQuestions)
	}
	return settings, ""
}

func captchaAnswerLines(input string) []string {
	var answers []string
	for line := range strings.SplitSeq(input, "\n") {
		if value := strings.TrimSpace(line); value != "" {
			answers = append(answers, value)
		}
	}
	return answers
}

func (d dashboard) validateGroupSettings(ctx context.Context, group dashboardGroup, settings *groupSettings, input string) string {
	if problem := d.validateSettings(ctx, settings, input, group.LogChannelID); problem != "" {
		return problem
	}
	if settings.CaptchaEnabled || settings.SpamEnabled && settings.SpamPunishment.Action > deleteMessage ||
		settings.NudityEnabled && settings.NudityPunishment.Action > deleteMessage {
		return d.validateMemberPunishments(ctx, group.ID, settings.CaptchaEnabled)
	}
	return ""
}

func (d dashboard) validateSettings(ctx context.Context, settings *groupSettings, input string, previousChannel int64) string {
	if !utf8.ValidString(settings.Rules) || strings.ContainsRune(settings.Rules, 0) || len(utf16.Encode([]rune(settings.Rules))) > 4096 {
		return "Use texto válido de até 4.096 caracteres nas regras do grupo."
	}
	if settings.WarningLimit < 1 || settings.WarningLimit > 10 {
		return "O limite de avisos deve ficar entre 1 e 10."
	}
	if problem := settings.Captcha.validate(); problem != "" {
		return problem
	}
	for _, rule := range []struct {
		label string
		value punishment
	}{{"spam", settings.SpamPunishment}, {"nudez", settings.NudityPunishment}} {
		if rule.value.Action < publishDetection || rule.value.Action > banMemberPermanently {
			return "Selecione uma ação válida para " + rule.label + "."
		}
		if rule.value.Minutes < 1 || rule.value.Minutes > maxPunishmentMinutes {
			return fmt.Sprintf("Informe uma duração de 1 minuto a 365 dias para %s. Cada mês equivale a 30 dias.", rule.label)
		}
	}
	if settings.AvatarLimit < 0 || settings.AvatarLimit > 100 {
		return "Informe de 0 a 100 análises de avatar por dia."
	}
	if settings.AvatarLimit > 0 && !d.spamReady {
		return "Configure GEMINI_API_KEY no serviço do bot para analisar avatares."
	}
	if settings.SpamEnabled && !d.spamReady {
		return "Configure GEMINI_API_KEY no serviço do bot para habilitar o anti-spam."
	}
	if input == "" {
		settings.LogChannelID = defaultLogChannelID
		return ""
	}
	id, err := strconv.ParseInt(input, 10, 64)
	if err != nil || id >= 0 {
		return "Informe o ID numérico do canal, começando com um sinal de menos."
	}
	settings.LogChannelID = id
	if id == previousChannel || id == defaultLogChannelID {
		return ""
	}
	ctx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	params := url.Values{"chat_id": {strconv.FormatInt(id, 10)}}
	var chat struct {
		ID   int64  `json:"id"`
		Type string `json:"type"`
	}
	if err := d.telegram.get(ctx, d.client, d.token, "getChat", params, &chat); err != nil || chat.ID != id || chat.Type != "channel" {
		return "O Telegram não confirmou o canal. Confira o ID e adicione o bot ao canal."
	}
	params.Set("user_id", strconv.FormatInt(d.bot.ID, 10))
	var member telegramMember
	if err := d.telegram.get(ctx, d.client, d.token, "getChatMember", params, &member); err != nil {
		return "Não foi possível verificar as permissões do bot no canal."
	}
	if member.Status != "creator" && (member.Status != "administrator" || !member.CanPostMessages) {
		return "Dê ao bot a permissão de publicar mensagens no canal."
	}
	return ""
}

func (d dashboard) validateMemberPunishments(parent context.Context, id int64, captchaEnabled bool) string {
	ctx, cancel := context.WithTimeout(parent, 5*time.Second)
	defer cancel()
	params := chatParams(id)
	var chat struct {
		ID   int64  `json:"id"`
		Type string `json:"type"`
	}
	if err := d.telegram.get(ctx, d.client, d.token, "getChat", params, &chat); err != nil || chat.ID != id {
		return "Não foi possível verificar o grupo no Telegram. Tente novamente."
	}
	if chat.Type != "supergroup" {
		if captchaEnabled {
			return "O captcha de boas-vindas exige um supergrupo do Telegram."
		}
		return "Silenciar ou banir exige um supergrupo do Telegram."
	}
	params.Set("user_id", strconv.FormatInt(d.bot.ID, 10))
	var member telegramMember
	if err := d.telegram.get(ctx, d.client, d.token, "getChatMember", params, &member); err != nil {
		return "Não foi possível verificar as permissões do bot no grupo. Tente novamente."
	}
	if !member.canBan() {
		if captchaEnabled {
			return "Dê ao bot a permissão de banir usuários para ativar o captcha de boas-vindas."
		}
		return "Dê ao bot a permissão de banir usuários para usar silêncio ou banimento."
	}
	return ""
}

func groupUsername(name string) string {
	if !telegramUsernamePattern.MatchString("@" + name) {
		return ""
	}
	return strings.ToLower(name)
}

func (d dashboard) routeGroup(w http.ResponseWriter, r *http.Request, suffix string) (dashboardGroup, error, bool) {
	ref := r.PathValue("id")
	id, key, err := d.store.groupRoute(r.Context(), ref)
	if err != nil {
		return dashboardGroup{}, err, false
	}
	if r.Method == http.MethodGet && strings.HasPrefix(ref, "-") && ref != key {
		target := url.URL{Path: d.basePath + "/groups/" + key + suffix, RawQuery: r.URL.RawQuery}
		http.Redirect(w, r, target.String(), http.StatusFound)
		return dashboardGroup{}, nil, true
	}
	if r.Method == http.MethodPost && ref != strconv.FormatInt(id, 10) && r.PostForm.Get("group_id") != strconv.FormatInt(id, 10) {
		http.Error(w, "Reabra as preferências do grupo.", http.StatusConflict)
		return dashboardGroup{}, nil, true
	}
	group, err := d.store.settings(r.Context(), id)
	group.Key = key
	return group, err, false
}

func (d dashboard) sendGroupMessage(w http.ResponseWriter, r *http.Request) {
	group, err, handled := d.routeGroup(w, r, "/messages")
	if handled {
		return
	}
	if errors.Is(err, pgx.ErrNoRows) {
		http.NotFound(w, r)
		return
	}
	if err != nil {
		http.Error(w, "Não foi possível consultar o grupo.", http.StatusServiceUnavailable)
		return
	}
	if r.PostForm.Get("group_id") != strconv.FormatInt(group.ID, 10) {
		http.Error(w, "Confira o grupo de destino.", http.StatusConflict)
		return
	}
	text := strings.ReplaceAll(r.PostForm.Get("message"), "\r\n", "\n")
	if strings.TrimSpace(text) == "" || utf8.RuneCountInString(text) > 4096 {
		http.Error(w, "Escreva uma mensagem de até 4.096 caracteres.", http.StatusUnprocessableEntity)
		return
	}
	bot := moderator{store: d.store, client: d.client, token: d.token, telegram: d.telegram}
	params := chatParams(group.ID)
	params.Set("parse_mode", "HTML")
	posted, err := bot.postMessage(r.Context(), params, markdownHTML(text))
	if err != nil {
		bot.record(r.Context(), group, 0, "Falha ao enviar mensagem pelo painel", err.Error())
		http.Error(w, "Não foi possível confirmar o envio. Confira o grupo antes de tentar novamente.", http.StatusBadGateway)
		return
	}
	bot.record(r.Context(), group, posted, "Mensagem enviada pelo painel", "Publicação confirmada pelo Telegram.")
	if r.Header.Get("Accept") == "application/json" {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	http.Redirect(w, r, d.basePath+"/groups/"+group.Key+"?sent=1", http.StatusSeeOther)
}
