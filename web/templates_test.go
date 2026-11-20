package web

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestTemplatesAdvertiseOPDS проверяет, что HTML-страницы сообщают читалкам
// (Foliate и другим) адрес OPDS-каталога. Это позволяет добавить сервер по
// корневому URL: клиент получает HTML и переходит по link rel="alternate".
func TestTemplatesAdvertiseOPDS(t *testing.T) {
	templates := []string{
		"auth.html",
		"author.html",
		"book_detail.html",
		"catalog.html",
		"series.html",
		"tag.html",
	}

	for _, name := range templates {
		t.Run(name, func(t *testing.T) {
			data, err := os.ReadFile(filepath.Join("templates", name))
			if err != nil {
				t.Fatal(err)
			}

			body := string(data)
			if !strings.Contains(body, `type="application/atom+xml;profile=opds-catalog`) {
				t.Fatalf("%s does not advertise an OPDS catalog", name)
			}
			if !strings.Contains(body, `href="/feed"`) {
				t.Fatalf("%s does not link to /feed", name)
			}
		})
	}
}

// TestTemplatesStartWithMarkup проверяет, что HTML-страница начинается с
// разметки, а не с перевода строки. Foliate определяет тип ответа по первому
// символу: если тело не начинается с '<', он пытается разобрать JSON.
// Перевод строки после {{define}} ломал добавление каталога по корневому URL.
func TestTemplatesStartWithMarkup(t *testing.T) {
	templates := []string{
		"auth.html",
		"author.html",
		"book_detail.html",
		"catalog.html",
		"series.html",
		"tag.html",
	}

	for _, name := range templates {
		t.Run(name, func(t *testing.T) {
			data, err := os.ReadFile(filepath.Join("templates", name))
			if err != nil {
				t.Fatal(err)
			}

			body := string(data)
			start := 0
			if idx := strings.Index(body, "{{define "); idx >= 0 {
				end := strings.Index(body[idx:], "}}")
				if end < 0 {
					t.Fatalf("%s: malformed define", name)
				}
				start = idx + end + len("}}")
			}
			if start >= len(body) || body[start] != '<' {
				t.Fatalf("%s: rendered page must start with markup, got %q", name, body[start:min(start+10, len(body))])
			}
		})
	}
}
