package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"
)

func TestLargeMediaUsesLocalTelegramFile(t *testing.T) {
	const fileSize = maxTelegramFile + 1
	filename := filepath.Join(t.TempDir(), "video.mp4")
	media, err := os.Create(filename)
	if err != nil {
		t.Fatal(err)
	}
	if err := media.Truncate(fileSize); err != nil {
		media.Close()
		t.Fatal(err)
	}
	if err := media.Close(); err != nil {
		t.Fatal(err)
	}
	api, err := parseTelegramEndpoint("http://127.0.0.1:8081/")
	if err != nil {
		t.Fatal(err)
	}
	calls := 0
	result, err := json.Marshal(map[string]any{"ok": true, "result": map[string]any{"file_path": filename, "file_size": fileSize}})
	if err != nil {
		t.Fatal(err)
	}
	m := moderator{token: "token-teste", client: &http.Client{Transport: telegramTransportFunc(func(r *http.Request) (*http.Response, error) {
		calls++
		if r.Method != http.MethodGet || r.URL.String() != "http://127.0.0.1:8081/bottoken-teste/getFile?file_id=video" {
			t.Fatalf("solicitação inesperada: %s %s", r.Method, r.URL)
		}
		return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(bytes.NewReader(result))}, nil
	})}}
	file := telegramFile{ID: "video", Size: fileSize}
	if _, err := m.openMedia(t.Context(), file); !errors.Is(err, errPublicMediaLimit) || calls != 0 {
		t.Fatalf("a API pública deve rejeitar a mídia antes da solicitação: chamadas=%d erro=%v", calls, err)
	}
	m.telegram = api
	opened, err := m.openMedia(t.Context(), file)
	if err != nil {
		t.Fatal(err)
	}
	defer opened.Close()
	if opened.Name() != filename || calls != 1 {
		t.Fatalf("esperava ler o arquivo do cache após uma solicitação: arquivo=%q chamadas=%d", opened.Name(), calls)
	}
}

func TestLocalVideoDownloadTimeout(t *testing.T) {
	api, err := parseTelegramEndpoint("http://127.0.0.1:8081")
	if err != nil {
		t.Fatal(err)
	}
	for _, tt := range []struct {
		name     string
		size     int64
		duration time.Duration
	}{
		{"vídeo pequeno", maxTelegramFile, mediaTimeout},
		{"vídeo grande", maxTelegramFile + 1, videoFetchLimit},
		{"tamanho desconhecido", 0, videoFetchLimit},
	} {
		t.Run(tt.name, func(t *testing.T) {
			var deadline time.Time
			m := moderator{telegram: api, token: "token-teste", client: &http.Client{
				Transport: telegramTransportFunc(func(r *http.Request) (*http.Response, error) {
					deadline, _ = r.Context().Deadline()
					return &http.Response{StatusCode: http.StatusBadGateway, Body: http.NoBody}, nil
				}),
			}}
			started := time.Now()
			if _, err := m.detectNudity(t.Context(), telegramFile{ID: "video", Size: tt.size}, "vídeo"); err == nil {
				t.Fatal("esperava falha simulada do getFile")
			}
			if deadline.Before(started.Add(tt.duration)) || deadline.After(time.Now().Add(tt.duration)) {
				t.Fatalf("prazo do getFile = %v, esperava %v", deadline.Sub(started), tt.duration)
			}
		})
	}
}

func TestExtractFramesFromLargeLocalVideo(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("a API local usa descritores em /proc no Linux")
	}
	for _, tool := range []string{"ffmpeg", "ffprobe"} {
		if _, err := exec.LookPath(tool); err != nil {
			t.Skipf("%s indisponível", tool)
		}
	}
	filename := filepath.Join(t.TempDir(), "video.avi")
	cmd := mediaCommand(t.Context(), "ffmpeg", "-v", "error", "-f", "lavfi", "-i", "testsrc2=size=640x480:rate=10:duration=5",
		"-c:v", "rawvideo", "-pix_fmt", "yuv420p", "-threads", "1", filename)
	if output, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("falha ao gerar vídeo: %v\n%s", err, output)
	}
	media, err := os.Open(filename)
	if err != nil {
		t.Fatal(err)
	}
	defer media.Close()
	info, err := media.Stat()
	if err != nil || info.Size() <= maxTelegramFile {
		t.Fatalf("vídeo de teste deve exceder 20 MB: info=%v erro=%v", info, err)
	}
	frames, err := extractFrames(t.Context(), media, "vídeo", true)
	if err != nil {
		t.Fatal(err)
	}
	const frameBytes = frameSize * frameSize * 3
	if len(frames) != 5*frameBytes {
		t.Fatalf("tamanho dos quadros=%d, esperava %d", len(frames), 5*frameBytes)
	}
	if bytes.Equal(frames[:frameBytes], frames[4*frameBytes:]) {
		t.Fatal("esperava quadros diferentes do início e do fim do vídeo")
	}
}

func testAdminMediaDebug(t *testing.T, m moderator) {
	var analyzed, notified int
	m.client = &http.Client{Transport: telegramTransportFunc(func(r *http.Request) (*http.Response, error) {
		if err := r.ParseForm(); err != nil {
			t.Fatal(err)
		}
		var result string
		switch {
		case strings.HasSuffix(r.URL.Path, "/getChatMember"):
			result = `{"status":"administrator"}`
		case strings.HasSuffix(r.URL.Path, "/getFile"):
			analyzed++
			return &http.Response{StatusCode: http.StatusBadGateway, Body: http.NoBody}, nil
		case strings.HasSuffix(r.URL.Path, "/getChatAdministrators"):
			result = `[{"status":"administrator","user":{"id":1234}}]`
		case strings.HasSuffix(r.URL.Path, "/sendMessage"):
			notified++
			body := r.PostForm.Get("text")
			if r.PostForm.Get("chat_id") != "1234" ||
				!strings.Contains(body, "Mensagem: "+strconv.Itoa(44+notified)) ||
				!strings.Contains(body, "Falha na análise de nudez") {
				t.Fatalf("notificação inesperada: %v", r.PostForm)
			}
			result = `{"message_id":77}`
		default:
			t.Fatalf("método inesperado para mídia isenta: %s", r.URL.Path)
		}
		return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(`{"ok":true,"result":` + result + `}`))}, nil
	})}
	message := telegramMessage{
		ID: 45, From: &telegramUser{ID: 1234}, Caption: "Legenda isenta",
		Photos: []telegramFile{{ID: "foto"}},
	}
	message.Chat.ID, message.Chat.Type = -101, "supergroup"
	m.moderate(t.Context(), &message)
	message.ID = 46
	message.SenderChat = &struct {
		ID int64 `json:"id"`
	}{ID: -101}
	m.moderate(t.Context(), &message)
	if analyzed != 2 || notified != 2 {
		t.Fatalf("mídias analisadas=%d, notificações=%d, esperava 2 de cada", analyzed, notified)
	}
}

func TestMediaDebugNotifiesOnlyGroupAdmins(t *testing.T) {
	for _, result := range []struct {
		mediaType, expected string
		nude                bool
		err                 error
	}{
		{"foto", "Nudez detectada.", true, nil},
		{"vídeo", "Nenhuma nudez detectada.", false, nil},
		{"vídeo", "Falha na análise de nudez. mídia excede 20 MB", false, errors.New("mídia excede 20 MB")},
	} {
		t.Run(result.expected, func(t *testing.T) {
			var recipients []string
			m := moderator{bot: telegramBot{ID: 123}, client: &http.Client{
				Transport: telegramTransportFunc(func(r *http.Request) (*http.Response, error) {
					if err := r.ParseForm(); err != nil {
						t.Fatal(err)
					}
					var response string
					switch {
					case strings.HasSuffix(r.URL.Path, "/getChatAdministrators"):
						if r.Form.Get("chat_id") != "-101" {
							t.Fatalf("consulta de administradores fora do grupo: %v", r.Form)
						}
						response = `[{"status":"creator","user":{"id":789}},{"status":"administrator","user":{"id":790}},{"status":"administrator","user":{"id":123,"is_bot":true}},{"status":"member","user":{"id":456}}]`
					case strings.HasSuffix(r.URL.Path, "/sendMessage"):
						recipients = append(recipients, r.PostForm.Get("chat_id"))
						body := r.PostForm.Get("text")
						for _, expected := range []string{
							"Grupo: -101", "Mensagem: 42", "Mídia: " + result.mediaType, "Tempo de análise: 12 ms", "Resultado: " + result.expected,
						} {
							if !strings.Contains(body, expected) {
								t.Errorf("notificação sem %q: %q", expected, body)
							}
						}
						if r.PostForm.Get("chat_id") == "789" {
							return &http.Response{StatusCode: http.StatusForbidden, Body: http.NoBody}, nil
						}
						response = `{"message_id":77}`
					default:
						t.Fatalf("método inesperado: %s", r.URL.Path)
					}
					return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(`{"ok":true,"result":` + response + `}`))}, nil
				}),
			}}
			m.sendMediaDebug(t.Context(), -101, 42, result.mediaType, 12*time.Millisecond, result.nude, result.err)
			if !slices.Equal(recipients, []string{"789", "790"}) {
				t.Fatalf("destinatários inesperados: %v", recipients)
			}
		})
	}
}
