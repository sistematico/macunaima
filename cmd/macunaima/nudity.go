package main

import (
	"bytes"
	"context"
	_ "embed"
	"errors"
	"fmt"
	"io"
	"log"
	"math"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

const (
	maxTelegramFile = 20 * 1000 * 1000
	maxLocalMediaMB = 1250
	maxLocalMedia   = maxLocalMediaMB * 1000 * 1000
	frameSize       = 320
	maxVideoFrames  = 24
	videoFormats    = "mov,matroska,webm,gif,avi,mpeg,mpegts,ogg"
	photoFormats    = "image2,jpeg_pipe,png_pipe,webp_pipe"
	mediaTimeout    = 45 * time.Second
	videoFetchLimit = 2 * time.Minute
	videoFrameLimit = 90 * time.Second
)

//go:embed moderation/nudity.py
var nudityScript string

var errPublicMediaLimit = errors.New("mídia excede 20 MB na API pública do Telegram. Use a API local para analisar mídias maiores")

func (m moderator) sendMediaDebug(parent context.Context, groupID, messageID int64, mediaType string, elapsed time.Duration, nude bool, analysisErr error) {
	ctx, cancel := context.WithTimeout(parent, 5*time.Second)
	defer cancel()
	result := "Nenhuma nudez detectada."
	switch {
	case analysisErr != nil:
		result = "Falha na análise de nudez. " + analysisErr.Error()
	case nude:
		result = "Nudez detectada."
	}
	body := fmt.Sprintf("Debug de mídia\nGrupo: %d\nMensagem: %d\nMídia: %s\nTempo de análise: %d ms\nResultado: %s",
		groupID, messageID, mediaType, elapsed.Milliseconds(), result)
	delivered, total, err := m.notifyAdmins(ctx, groupID, body)
	if err != nil && parent.Err() == nil {
		log.Printf("grupo=%d mensagem=%d falha ao consultar administradores para debug de mídia: %v", groupID, messageID, err)
	} else if delivered < total && parent.Err() == nil {
		log.Printf("grupo=%d mensagem=%d debug de mídia entregue a %d de %d administradores", groupID, messageID, delivered, total)
	}
}

func (message telegramMessage) media() (*telegramFile, string) {
	var best *telegramFile
	for _, photo := range message.Photos {
		if best == nil || int64(photo.Width)*int64(photo.Height) > int64(best.Width)*int64(best.Height) {
			selected := photo
			best = &selected
		}
	}
	if best != nil {
		return best, "foto"
	}
	for _, video := range []*telegramFile{message.Video, message.VideoNote, message.Animation} {
		if video != nil {
			return video, "vídeo"
		}
	}
	if message.Document != nil {
		switch mime := strings.ToLower(message.Document.MIME); {
		case mime == "image/gif", strings.HasPrefix(mime, "video/"):
			return message.Document, "vídeo"
		case strings.HasPrefix(mime, "image/"):
			return message.Document, "foto"
		}
	}
	return nil, ""
}

func (m moderator) detectNudity(parent context.Context, file telegramFile, mediaType string) (bool, error) {
	if !m.telegram.isLocal() || mediaType != "vídeo" || (file.Size > 0 && file.Size <= maxTelegramFile) {
		ctx, cancel := context.WithTimeout(parent, mediaTimeout)
		defer cancel()
		parent = ctx
	}
	fetchCtx, cancelFetch := context.WithTimeout(parent, videoFetchLimit)
	media, err := m.openMedia(fetchCtx, file)
	cancelFetch()
	if err != nil {
		return false, err
	}
	if !m.telegram.isLocal() {
		defer os.Remove(media.Name())
	}
	defer media.Close()
	frameCtx, cancelFrames := context.WithTimeout(parent, videoFrameLimit)
	frames, err := extractFrames(frameCtx, media, mediaType, m.telegram.isLocal())
	cancelFrames()
	if err != nil {
		return false, err
	}
	ctx, cancel := context.WithTimeout(parent, mediaTimeout)
	defer cancel()
	python := m.python
	if python == "" {
		python = "python3"
	}
	command := mediaCommand(ctx, python, "-I", "-c", nudityScript)
	command.Stdin = bytes.NewReader(frames)
	result, err := command.Output()
	if errors.Is(ctx.Err(), context.DeadlineExceeded) {
		return false, errors.New("tempo limite da análise de nudez excedido")
	}
	if err != nil {
		return false, errors.New("falha no avmosaic. Verifique NUDITY_PYTHON e a instalação do modelo")
	}
	switch strings.TrimSpace(string(result)) {
	case "true":
		return true, nil
	case "false":
		return false, nil
	default:
		return false, errors.New("o avmosaic retornou um veredito inválido")
	}
}

func (m moderator) openMedia(ctx context.Context, file telegramFile) (*os.File, error) {
	client := *m.client
	limit := int64(maxTelegramFile)
	limitErr := errPublicMediaLimit
	if m.telegram.isLocal() {
		limit = maxLocalMedia
		limitErr = fmt.Errorf("mídia excede o limite local de %d MB", maxLocalMediaMB)
		// No modo local, o Telegram pode baixar o arquivo antes de responder.
		client.Timeout = 0
	}
	if file.Size > limit {
		return nil, limitErr
	}
	var remote struct {
		Path string `json:"file_path"`
		Size int64  `json:"file_size"`
	}
	if err := m.telegram.get(ctx, &client, m.token, "getFile", url.Values{"file_id": {file.ID}}, &remote); err != nil {
		if errors.Is(ctx.Err(), context.DeadlineExceeded) {
			return nil, errors.New("tempo limite ao obter a mídia do Telegram")
		}
		return nil, fmt.Errorf("falha ao obter a mídia: %w", err)
	}
	if remote.Size > limit {
		return nil, limitErr
	}
	if m.telegram.isLocal() {
		if !filepath.IsAbs(remote.Path) {
			return nil, errors.New("a API local do Telegram deve usar --local e retornar um caminho absoluto")
		}
		info, err := os.Stat(remote.Path)
		if err != nil || !info.Mode().IsRegular() || info.Size() == 0 {
			return nil, errors.New("mídia indisponível no disco. Verifique o caminho compartilhado e as permissões da API local")
		}
		if info.Size() > limit {
			return nil, limitErr
		}
		media, err := os.Open(remote.Path)
		if err != nil {
			return nil, errors.New("falha ao abrir a mídia da API local. Verifique as permissões")
		}
		return media, nil
	}
	if remote.Path == "" || path.Clean(remote.Path) != remote.Path || path.IsAbs(remote.Path) ||
		remote.Path == ".." || strings.HasPrefix(remote.Path, "../") {
		return nil, errors.New("o Telegram não retornou um caminho de arquivo válido")
	}
	media, err := os.CreateTemp("", "macunaima-media-*")
	if err != nil {
		return nil, errors.New("falha ao criar o arquivo temporário")
	}
	if err := m.downloadMedia(ctx, media, remote.Path); err != nil {
		media.Close()
		os.Remove(media.Name())
		return nil, err
	}
	return media, nil
}

func (m moderator) downloadMedia(ctx context.Context, output io.Writer, remotePath string) error {
	endpoint := url.URL{Scheme: "https", Host: "api.telegram.org", Path: "/file/bot" + m.token + "/" + remotePath}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint.String(), nil)
	if err != nil {
		return errors.New("falha ao preparar o download da mídia")
	}
	resp, err := m.client.Do(req)
	if err != nil {
		return errors.New("falha ao baixar mídia do Telegram")
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("o download da mídia retornou HTTP %d", resp.StatusCode)
	}
	if resp.ContentLength > maxTelegramFile {
		return errPublicMediaLimit
	}
	n, err := io.Copy(output, io.LimitReader(resp.Body, maxTelegramFile+1))
	if err != nil || n == 0 {
		return errors.New("falha ao gravar a mídia baixada")
	}
	if n > maxTelegramFile {
		return errPublicMediaLimit
	}
	return nil
}

func extractFrames(ctx context.Context, media *os.File, mediaType string, local bool) ([]byte, error) {
	filename := media.Name()
	command := func(name string, args ...string) *exec.Cmd {
		cmd := mediaCommand(ctx, name, args...)
		if local {
			cmd.ExtraFiles = []*os.File{media}
		}
		return cmd
	}
	if local {
		// O caminho do cache do Telegram pode conter o token do bot.
		filename = "/proc/self/fd/3"
	}
	formats, count := photoFormats, 1
	filter := fmt.Sprintf("scale=%d:%d:force_original_aspect_ratio=decrease,pad=%d:%d:(ow-iw)/2:(oh-ih)/2",
		frameSize, frameSize, frameSize, frameSize)
	var duration float64
	var seek bool
	if mediaType == "vídeo" {
		formats, count = videoFormats, maxVideoFrames
		probe := command("ffprobe", "-v", "error", "-protocol_whitelist", "file",
			"-format_whitelist", formats, "-show_entries", "format=duration",
			"-of", "default=noprint_wrappers=1:nokey=1", filename)
		result, err := probe.Output()
		if err != nil {
			if errors.Is(ctx.Err(), context.DeadlineExceeded) {
				return nil, errors.New("tempo limite da inspeção do vídeo com ffprobe excedido")
			}
			return nil, errors.New("falha ao inspecionar o vídeo com ffprobe")
		}
		var parseErr error
		duration, parseErr = strconv.ParseFloat(strings.TrimSpace(string(result)), 64)
		if parseErr != nil || duration <= 0 || math.IsInf(duration, 0) || math.IsNaN(duration) {
			return nil, errors.New("o vídeo não informou uma duração válida")
		}
		info, err := media.Stat()
		if err != nil {
			return nil, errors.New("falha ao consultar o tamanho do vídeo")
		}
		seek = info.Size() > maxTelegramFile
		if !seek {
			fps := math.Min(1, float64(count)/duration)
			filter = fmt.Sprintf("fps=%.9f:start_time=0:round=up:eof_action=pass,%s", fps, filter)
		}
	}
	extract := func(frameCount int, inputOptions ...string) ([]byte, error) {
		args := []string{"-v", "error", "-xerror", "-nostdin", "-protocol_whitelist", "file,pipe",
			"-format_whitelist", formats, "-threads", "1", "-max_pixels", "16777216"}
		args = append(args, inputOptions...)
		args = append(args, "-i", filename, "-map", "0:v:0", "-vf", filter, "-filter_threads", "1", "-frames:v", strconv.Itoa(frameCount),
			"-c:v", "rawvideo", "-pix_fmt", "bgr24", "-threads", "1", "-f", "rawvideo", "pipe:1")
		data, err := command("ffmpeg", args...).Output()
		if ctx.Err() == context.DeadlineExceeded {
			return nil, errors.New("tempo limite da extração de quadros excedido")
		}
		if err != nil || len(data) == 0 || len(data)%(frameSize*frameSize*3) != 0 {
			return nil, errors.New("falha ao extrair quadros com FFmpeg ou formato de mídia incompatível")
		}
		return data, nil
	}
	if !seek {
		return extract(count)
	}
	interval := math.Max(1, duration/float64(count))
	frames := make([]byte, 0, count*frameSize*frameSize*3)
	for i := 0; i < count && float64(i)*interval < duration; i++ {
		position := strconv.FormatFloat(float64(i)*interval, 'f', 6, 64)
		frame, err := extract(1, "-ss", position)
		if err != nil {
			return nil, err
		}
		frames = append(frames, frame...)
	}
	return frames, nil
}

func mediaCommand(ctx context.Context, name string, args ...string) *exec.Cmd {
	command := exec.CommandContext(ctx, name, args...)
	command.Env = []string{"PATH=" + os.Getenv("PATH"), "LANG=C.UTF-8", "OMP_NUM_THREADS=1", "OPENBLAS_NUM_THREADS=1"}
	return command
}
