package main

import (
	"fmt"
	"math/rand/v2"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"
)

const (
	captchaGrid      = "grid"
	captchaFrequency = "frequency"
	captchaMixed     = "mixed"
	captchaMath      = "math"
	captchaCode      = "code"
	captchaCustom    = "custom"

	maxCaptchaQuestions = 10

	maxCaptchaTimeoutMinutes = 1440
)

type captchaSettings struct {
	TimeoutMinutes int
	Choices        int
	ReentryMinutes int
	Mode           string
	Questions      []captchaQuestion
}

type captchaQuestion struct {
	Prompt  string   `json:"prompt"`
	Correct []string `json:"correct"`
	Wrong   []string `json:"wrong"`
}

type captchaOption struct {
	Label string
	Value int
}

func (s captchaSettings) validate() string {
	switch {
	case s.TimeoutMinutes < 1 || s.TimeoutMinutes > maxCaptchaTimeoutMinutes:
		return fmt.Sprintf("Informe um prazo de 1 a %d minutos para responder ao captcha.", maxCaptchaTimeoutMinutes)
	case s.Choices < 2 || s.Choices > 6:
		return "Informe entre 2 e 6 alternativas para o captcha."
	case s.ReentryMinutes < 1 || s.ReentryMinutes > 1440:
		return "Informe um tempo de espera de 1 a 1440 minutos para voltar ao grupo."
	}
	switch s.Mode {
	case captchaMath, captchaCode, captchaGrid, captchaFrequency, captchaMixed, captchaCustom:
	default:
		return "Selecione um tipo válido de captcha."
	}
	switch {
	case s.Mode == captchaCustom && len(s.Questions) == 0:
		return "Cadastre pelo menos uma pergunta para usar o captcha personalizado."
	case len(s.Questions) > maxCaptchaQuestions:
		return fmt.Sprintf("Cadastre até %d perguntas para o captcha.", maxCaptchaQuestions)
	}
	for i, question := range s.Questions {
		if problem := question.validate(s); problem != "" {
			return fmt.Sprintf("Pergunta %d do captcha. %s", i+1, problem)
		}
	}
	return ""
}

func (q captchaQuestion) validate(settings captchaSettings) string {
	minWrong := 1
	if settings.Mode == captchaCustom {
		minWrong = settings.Choices - 1
	}
	switch {
	case !validCaptchaText(q.Prompt, 180):
		return "Digite uma pergunta de até 180 caracteres em uma única linha."
	case len(q.Correct) < 1 || len(q.Correct) > 6:
		return "Informe de 1 a 6 respostas corretas."
	case len(q.Wrong) < minWrong || len(q.Wrong) > 12:
		return fmt.Sprintf("Informe de %d a 12 alternativas incorretas.", minWrong)
	}
	seen := make(map[string]bool)
	for _, answers := range [][]string{q.Correct, q.Wrong} {
		for _, answer := range answers {
			if !validCaptchaText(answer, 40) {
				return "Use até 40 caracteres por alternativa."
			}
			key := strings.ToLower(answer)
			if seen[key] {
				return "Use alternativas diferentes entre si."
			}
			seen[key] = true
		}
	}
	return ""
}

func validCaptchaText(value string, limit int) bool {
	return value != "" && utf8.ValidString(value) && utf8.RuneCountInString(value) <= limit &&
		strings.IndexFunc(value, unicode.IsControl) == -1
}

func (s captchaSettings) challenge() (question string, answer int, options []captchaOption) {
	switch s.Mode {
	case captchaCustom:
		if len(s.Questions) == 0 {
			return "", 0, nil
		}
		q := s.Questions[rand.IntN(len(s.Questions))]
		if len(q.Correct) == 0 || len(q.Wrong) < s.Choices-1 {
			return "", 0, nil
		}
		correct := q.Correct[rand.IntN(len(q.Correct))]
		labels := []string{correct}
		for _, index := range rand.Perm(len(q.Wrong))[:s.Choices-1] {
			labels = append(labels, q.Wrong[index])
		}
		return captchaLabels(q.Prompt, labels)
	case captchaGrid, captchaFrequency, captchaMixed:
		return emojiCaptcha(s.Mode, s.Choices)
	case captchaCode:
		answer = 1000 + rand.IntN(9000)
		var wrong []int
		for _, place := range [...]int{1, 10, 100, 1000} {
			digit := answer / place % 10
			for replacement := range 10 {
				candidate := answer + (replacement-digit)*place
				if candidate != answer && candidate >= 1000 {
					wrong = append(wrong, candidate)
				}
			}
		}
		return fmt.Sprintf("Qual alternativa corresponde ao código %d?", answer), answer, numericCaptchaOptions(answer, wrong, s.Choices)
	default:
		a, b := rand.IntN(9)+1, rand.IntN(9)+1
		answer = a + b
		var wrong []int
		for candidate := max(1, answer-6); candidate <= answer+6; candidate++ {
			if candidate != answer {
				wrong = append(wrong, candidate)
			}
		}
		return fmt.Sprintf("Quanto é %d + %d?", a, b), answer, numericCaptchaOptions(answer, wrong, s.Choices)
	}
}

func numericCaptchaOptions(answer int, wrong []int, count int) []captchaOption {
	options := []captchaOption{{Label: strconv.Itoa(answer), Value: answer}}
	for _, index := range rand.Perm(len(wrong))[:count-1] {
		value := wrong[index]
		options = append(options, captchaOption{Label: strconv.Itoa(value), Value: value})
	}
	rand.Shuffle(len(options), func(i, j int) { options[i], options[j] = options[j], options[i] })
	return options
}

// A primeira alternativa é a correta. O callback leva apenas a posição após o sorteio.
func captchaLabels(prompt string, labels []string) (string, int, []captchaOption) {
	options := make([]captchaOption, len(labels))
	var answer int
	for i, index := range rand.Perm(len(labels)) {
		options[i] = captchaOption{Label: labels[index], Value: i}
		if index == 0 {
			answer = i
		}
	}
	return prompt, answer, options
}

func emojiCaptcha(mode string, choices int) (string, int, []captchaOption) {
	icons := []string{"🍎", "🐸", "🚗", "🌙", "🎲", "🍇", "🐳", "🎸", "🌵", "🍕", "🐝", "🔑", "🚀", "🐢", "👑", "🎁"}
	rand.Shuffle(len(icons), func(i, j int) { icons[i], icons[j] = icons[j], icons[i] })
	if mode == captchaGrid || (mode == captchaMixed && rand.IntN(2) == 0) {
		row, col := rand.IntN(3), rand.IntN(3)
		side := "esquerda"
		index := row*3 + col
		if rand.IntN(2) == 0 {
			side = "direita"
			index = row*3 + 2 - col
		}
		prompt := fmt.Sprintf("Na %dª linha de cima para baixo, qual é o %dº emoji a partir da %s?", row+1, col+1, side)
		for i := 0; i < 9; i += 3 {
			prompt += "\n" + strings.Join(icons[i:i+3], "  ")
		}
		icons[0], icons[index] = icons[index], icons[0]
		rand.Shuffle(8, func(i, j int) { icons[i+1], icons[j+1] = icons[j+1], icons[i+1] })
		return captchaLabels(prompt, icons[:choices])
	}

	// Cada par ordenado de contagens distintas tem uma única resposta.
	items := []string{icons[0], icons[1], icons[1], icons[2], icons[2], icons[2]}
	rand.Shuffle(len(items), func(i, j int) { items[i], items[j] = items[j], items[i] })
	pairs := [][2]int{{0, 1}, {0, 2}, {1, 0}, {1, 2}, {2, 0}, {2, 1}}
	rand.Shuffle(len(pairs), func(i, j int) { pairs[i], pairs[j] = pairs[j], pairs[i] })
	labels := make([]string, choices)
	for i, pair := range pairs[:choices] {
		labels[i] = icons[pair[0]] + " " + icons[pair[1]]
	}
	counts := []string{"1 vez", "2 vezes", "3 vezes"}
	first, second := pairs[0][0], pairs[0][1]
	prompt := fmt.Sprintf("Escolha o par nesta ordem: primeiro o emoji que aparece %s, depois o que aparece %s.\n%s", counts[first], counts[second], strings.Join(items, " "))
	return captchaLabels(prompt, labels)
}
