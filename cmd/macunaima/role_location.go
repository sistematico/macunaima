package main

import (
	_ "embed"
	"strings"
	"time"
	"unicode"

	"golang.org/x/text/unicode/norm"
)

type city struct{ name, uf, region string }

// IBGE, API de Localidades, municípios em formato nivelado.
//
//go:embed municipios.tsv
var locations string

func locationWords(s string) string {
	s = strings.Map(func(r rune) rune {
		if unicode.Is(unicode.Mn, r) {
			return -1
		}
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			return unicode.ToLower(r)
		}
		return ' '
	}, norm.NFD.String(s))
	return strings.Join(strings.Fields(s), " ")
}

var municipalities = map[string][]city{}
var states = map[string]string{}
var maxWords int

func init() {
	for line := range strings.Lines(locations) {
		fields := strings.Split(strings.TrimSpace(line), "\t")
		uf, name := fields[0], fields[2]
		states[locationWords(fields[1])] = uf
		states[strings.ToLower(uf)] = uf
		key := locationWords(name)
		municipalities[key] = append(municipalities[key], city{name, uf, fields[3]})
		maxWords = max(maxWords, len(strings.Fields(key)))
	}
}

func splitUF(handle string) (string, string, bool) {
	i := strings.LastIndexByte(handle, ' ')
	if i < 0 {
		return "", "", false
	}
	return handle[:i], handle[i+1:], true
}

func groupCity(username, title, description string) (city, bool) {
	// Um endereço público no formato cidade_uf identifica o próprio grupo.
	handle := locationWords(username)
	if name, uf, ok := splitUF(handle); ok {
		for _, c := range municipalities[name] {
			if strings.EqualFold(c.uf, uf) {
				return c, true
			}
		}
	}

	hints := map[string]bool{}
	matches := map[string]bool{}
	for _, s := range []string{handle, title, description} {
		words := strings.Fields(locationWords(s))
		for len(words) > 0 {
			n := min(len(words), maxWords)
			for ; n > 0; n-- {
				key := strings.Join(words[:n], " ")
				if uf := states[key]; uf != "" && (key != "se" || strings.Contains(s, "SE") || strings.HasSuffix(s, "_se")) {
					hints[uf] = true
				}
				if len(municipalities[key]) > 0 {
					matches[key] = true
					break
				}
				if states[key] != "" {
					break
				}
			}
			words = words[max(1, n):]
		}
	}
	if len(hints) > 1 {
		return city{}, false
	}
	var found city
	for key := range matches {
		// Um estado por extenso também pode ser o nome de um município.
		if len(matches) > 1 && states[key] != "" {
			continue
		}
		for _, c := range municipalities[key] {
			if len(hints) > 0 && !hints[c.uf] {
				continue
			}
			if len(hints) == 0 {
				// Palavras comuns em títulos de grupos também nomeiam municípios.
				switch key {
				case "grupo", "amigos", "familia", "luz", "paz", "festa", "saude", "uniao", "liberdade", "alegria", "feliz", "progresso", "esperanca", "solidariedade", "central", "comunidade", "eventos", "brasil":
					continue
				}
			}
			if found.uf != "" {
				return city{}, false
			}
			found = c
		}
	}
	return found, found.uf != ""
}

func (c city) date(now time.Time) string {
	offset := -3
	switch c.uf {
	case "AC":
		offset = -5
	case "MS", "MT", "RO", "RR", "AM":
		offset = -4
	}
	switch c.name {
	case "Fernando de Noronha":
		offset = -2
	case "Atalaia do Norte", "Benjamin Constant", "Boca do Acre", "Eirunepé", "Envira", "Guajará", "Ipixuna", "Itamarati", "Jutaí", "Lábrea", "Pauini", "São Paulo de Olivença", "Tabatinga":
		if c.uf == "AM" {
			offset = -5
		}
	}
	return now.In(time.FixedZone("", offset*3600)).Format(time.DateOnly)
}
