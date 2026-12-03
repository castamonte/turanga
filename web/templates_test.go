package web

import (
	"database/sql"
	"html/template"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"turanga/models"
	"turanga/nostr"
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
		"request.html",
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
		"request.html",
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

// TestLoadTemplates проверяет, что все HTML-шаблоны приложения парсятся
// без ошибок и содержат ожидаемые определения.
func TestLoadTemplates(t *testing.T) {
	w := &WebInterface{rootPath: ".."}
	tmpl, err := w.loadTemplates()
	if err != nil {
		t.Fatalf("loadTemplates: %v", err)
	}
	if tmpl == nil {
		t.Fatal("loadTemplates returned nil template")
	}

	for _, name := range []string{
		"auth",
		"author",
		"book_detail.html",
		"catalog",
		"catalog_items",
		"request",
		"series",
		"tag",
		"upload",
	} {
		if tmpl.Lookup(name) == nil {
			t.Errorf("template %q not defined", name)
		}
	}
}

// TestTemplateRendering проверяет, что ключевые шаблоны выполняются
// с минимальными данными без ошибок.
func TestTemplateRendering(t *testing.T) {
	w := &WebInterface{rootPath: ".."}
	tmpl, err := w.loadTemplates()
	if err != nil {
		t.Fatalf("loadTemplates: %v", err)
	}

	t.Run("auth", func(t *testing.T) {
		var buf strings.Builder
		err := tmpl.ExecuteTemplate(&buf, "auth", struct {
			ErrorMessage string
			SetupMode    bool
		}{SetupMode: true})
		if err != nil {
			t.Fatalf("execute auth: %v", err)
		}
		body := buf.String()
		for _, want := range []string{"Настройка пароля", `href="/feed"`} {
			if !strings.Contains(body, want) {
				t.Fatalf("auth output does not contain %q", want)
			}
		}
	})

	t.Run("upload", func(t *testing.T) {
		var buf strings.Builder
		if err := tmpl.ExecuteTemplate(&buf, "upload", nil); err != nil {
			t.Fatalf("execute upload: %v", err)
		}
	})
}

func TestTemplateRenderingMore(t *testing.T) {
	w := &WebInterface{rootPath: ".."}
	tmpl, err := w.loadTemplates()
	if err != nil {
		t.Fatalf("loadTemplates: %v", err)
	}

	t.Run("catalog_items", func(t *testing.T) {
		books := []models.BookWeb{
			{ID: 1, Title: "Книга", FileHash: "0123456789abcdef", AuthorsStr: "Автор", Files: []models.BookFileWeb{{Type: "fb2", URL: "/download/0123456789abcdef"}}},
		}
		var buf strings.Builder
		if err := tmpl.ExecuteTemplate(&buf, "catalog_items", books); err != nil {
			t.Fatalf("execute catalog_items: %v", err)
		}
		body := buf.String()
		if !strings.Contains(body, "/book/0123456789abcdef") || !strings.Contains(body, "Книга") {
			t.Fatalf("catalog_items output missing expected content: %s", body)
		}
		if !strings.Contains(body, `class="book-card-title" title="Книга"`) {
			t.Fatalf("catalog_items title tooltip missing: %s", body)
		}
	})
}

func renderTemplateForTest(t *testing.T, tmpl *template.Template, name string, data any) string {
	t.Helper()
	var buf strings.Builder
	if err := tmpl.ExecuteTemplate(&buf, name, data); err != nil {
		t.Fatalf("execute %s: %v", name, err)
	}
	return buf.String()
}

func testTemplateBook() models.BookWeb {
	return models.BookWeb{
		ID:           1,
		Title:        "Тестовая книга",
		AuthorsStr:   "Иван Петров",
		FileHash:     "0123456789abcdef",
		Series:       "Серия",
		SeriesNumber: "2",
		TagsStr:      "фантастика",
		FileType:     "fb2",
		FileSize:     1234,
		Files: []models.BookFileWeb{{
			URL:      "/download/0123456789abcdef",
			Type:     "fb2",
			FileHash: "0123456789abcdef",
			FileSize: 1234,
		}},
	}
}

// TestTemplateRenderingCatalogAndLists проверяет, что основные страницы
// каталога рендерятся с реальными структурами данных и содержат ссылки
// на книгу по file_hash, пагинацию и версию под логотипом.
func TestTemplateRenderingCatalogAndLists(t *testing.T) {
	w := &WebInterface{rootPath: ".."}
	tmpl, err := w.loadTemplates()
	if err != nil {
		t.Fatalf("loadTemplates: %v", err)
	}
	book := testTemplateBook()
	base := map[string]any{
		"Books":           []models.BookWeb{book},
		"TotalItems":      1,
		"TotalPages":      1,
		"CurrentPage":     1,
		"PerPage":         20,
		"PageNumbers":     []int{1},
		"StartPage":       1,
		"EndPage":         1,
		"PrevPage":        0,
		"NextPage":        0,
		"IsAuthenticated": false,
	}

	t.Run("catalog", func(t *testing.T) {
		data := map[string]any{}
		for k, v := range base {
			data[k] = v
		}
		data["AppTitle"] = "v0.4-test"
		data["CatalogTitle"] = "Моя библиотека"
		data["Query"] = ""
		data["I2PReady"] = false
		data["I2PMessage"] = "I2P недоступен"
		data["NostrEnabled"] = false
		data["NostrMessage"] = "Nostr недоступен"

		body := renderTemplateForTest(t, tmpl, "catalog", data)
		for _, want := range []string{
			"/static/turanga.png",
			`href="https://github.com/castamonte/turanga/"`,
			"v0.4-test",
			"/book/0123456789abcdef",
			"Тестовая книга",
			`href="/feed"`,
		} {
			if !strings.Contains(body, want) {
				t.Fatalf("catalog output missing %q", want)
			}
		}
		if idxLogo, idxVersion := strings.Index(body, "/static/turanga.png"), strings.Index(body, "v0.4-test"); idxLogo < 0 || idxVersion < 0 || idxVersion < idxLogo {
			t.Fatalf("version must be rendered below the logo: logo=%d version=%d", idxLogo, idxVersion)
		}
	})

	t.Run("author", func(t *testing.T) {
		data := map[string]any{}
		for k, v := range base {
			data[k] = v
		}
		data["AuthorID"] = 7
		data["AuthorName"] = "Иван Петров"
		data["AuthorLastNameLower"] = "петров"
		data["SeriesOrder"] = []string{"Серия"}
		data["SeriesGroups"] = map[string]any{
			"Серия": map[string]any{"Name": "Серия", "Books": []models.BookWeb{book}},
		}

		body := renderTemplateForTest(t, tmpl, "author", data)
		if !strings.Contains(body, "Иван Петров") || !strings.Contains(body, "/book/0123456789abcdef") {
			t.Fatalf("author output missing expected content: %s", body)
		}
		if !strings.Contains(body, `class="book-card-title" title="Тестовая книга"`) {
			t.Fatalf("author title tooltip missing: %s", body)
		}
	})

	t.Run("series", func(t *testing.T) {
		data := map[string]any{}
		for k, v := range base {
			data[k] = v
		}
		data["SeriesName"] = "Серия"
		body := renderTemplateForTest(t, tmpl, "series", data)
		if !strings.Contains(body, "Серия") || !strings.Contains(body, "/book/0123456789abcdef") {
			t.Fatalf("series output missing expected content: %s", body)
		}
		if !strings.Contains(body, `class="book-card-title" title="Тестовая книга"`) {
			t.Fatalf("series title tooltip missing: %s", body)
		}
	})

	t.Run("tag", func(t *testing.T) {
		data := map[string]any{}
		for k, v := range base {
			data[k] = v
		}
		data["TagName"] = "фантастика"
		body := renderTemplateForTest(t, tmpl, "tag", data)
		if !strings.Contains(body, "фантастика") || !strings.Contains(body, "/book/0123456789abcdef") {
			t.Fatalf("tag output missing expected content: %s", body)
		}
		if !strings.Contains(body, `class="book-card-title" title="Тестовая книга"`) {
			t.Fatalf("tag title tooltip missing: %s", body)
		}
	})
}

// TestTemplateRenderingBookDetailGating проверяет условное отображение
// прямой ссылки и I2P-кнопки на странице книги.
func TestTemplateRenderingBookDetailGating(t *testing.T) {
	w := &WebInterface{rootPath: ".."}
	tmpl, err := w.loadTemplates()
	if err != nil {
		t.Fatalf("loadTemplates: %v", err)
	}
	book := testTemplateBook()
	newData := func(showDirect, i2pReady bool) map[string]any {
		return map[string]any{
			"Book":               &book,
			"Authors":            []models.AuthorInfo{{ID: 1, Name: "Иван Петров"}},
			"IsAuthenticated":    false,
			"Title":              book.Title,
			"FileType":           book.FileType,
			"I2PAddress":         "abcdefghijklmnopqrstuvwxyz234567abcdefghijklmnopqrst.b32.i2p",
			"I2PReady":           i2pReady,
			"I2PState":           "ready",
			"I2PMessage":         "I2P-туннель готов.",
			"ShowDirectDownload": showDirect,
		}
	}

	body := renderTemplateForTest(t, tmpl, "book_detail.html", newData(true, false))
	if !strings.Contains(body, `href="/download/0123456789abcdef"`) {
		t.Fatal("direct download link must be visible when enabled")
	}
	if strings.Contains(body, "Прямая ссылка на скачивание доступна после авторизации") {
		t.Fatal("unexpected auth hint when direct download is enabled")
	}

	body = renderTemplateForTest(t, tmpl, "book_detail.html", newData(false, false))
	if strings.Contains(body, `href="/download/0123456789abcdef"`) {
		t.Fatal("direct download link must be hidden when disabled")
	}
	if !strings.Contains(body, "Прямая ссылка на скачивание доступна после авторизации") {
		t.Fatal("missing auth hint when direct download is disabled")
	}

	body = renderTemplateForTest(t, tmpl, "book_detail.html", newData(false, true))
	if !strings.Contains(body, "i2p-copy-btn") || !strings.Contains(body, "data-filehash=\"0123456789abcdef\"") {
		t.Fatal("I2P copy button must remain available when the tunnel is ready")
	}
}

// TestTemplateRenderingRequestGating проверяет, что новая форма запроса
// показывается только при готовности I2P и Nostr.
func TestTemplateRenderingRequestGating(t *testing.T) {
	w := &WebInterface{rootPath: ".."}
	tmpl, err := w.loadTemplates()
	if err != nil {
		t.Fatalf("loadTemplates: %v", err)
	}
	newData := func(i2pReady, nostrEnabled bool) map[string]any {
		return map[string]any{
			"CatalogTitle":       "Каталог",
			"AppTitle":           "v0.4-test",
			"ShowResponses":      false,
			"Success":            false,
			"ResponseGroups":     []ResponseGroup{},
			"RequestInfo":        RequestInfo{},
			"Query":              "",
			"NostrRelays":        []string{"wss://relay.example"},
			"NostrRelayStatuses": []nostr.RelayStatus{{URL: "wss://relay.example", Status: "connected"}},
			"I2PReady":           i2pReady,
			"I2PState":           "idle",
			"I2PAddress":         "",
			"I2PMessage":         "I2P ещё не готов",
			"NostrEnabled":       nostrEnabled,
			"NostrMessage":       "Nostr недоступен",
		}
	}

	body := renderTemplateForTest(t, tmpl, "request", newData(true, true))
	if !strings.Contains(body, `id="nostr-request-form"`) || !strings.Contains(body, `action="/request"`) {
		t.Fatal("request form must be rendered when I2P and Nostr are ready")
	}
	if !strings.Contains(body, `id="service-status-body" class="collapse"`) ||
		!strings.Contains(body, `aria-expanded="false" aria-controls="service-status-body"`) {
		t.Fatal("service status panel must be collapsed by default")
	}

	body = renderTemplateForTest(t, tmpl, "request", newData(false, true))
	if strings.Contains(body, `id="nostr-request-form"`) {
		t.Fatal("request form must be hidden when I2P is not ready")
	}
	if !strings.Contains(body, "Состояние I2P и Nostr") || !strings.Contains(body, "I2P ещё не готов") {
		t.Fatal("diagnostics must remain visible on the request page")
	}

	body = renderTemplateForTest(t, tmpl, "request", newData(true, false))
	if strings.Contains(body, `id="nostr-request-form"`) {
		t.Fatal("request form must be hidden when Nostr is disabled")
	}
}

// TestTemplateRenderingRequestResponses проверяет рендер страницы с ответами.
func TestTemplateRenderingRequestResponses(t *testing.T) {
	w := &WebInterface{rootPath: ".."}
	tmpl, err := w.loadTemplates()
	if err != nil {
		t.Fatalf("loadTemplates: %v", err)
	}
	data := map[string]any{
		"CatalogTitle":  "Каталог",
		"AppTitle":      "v0.4-test",
		"ShowResponses": true,
		"RequestInfo": RequestInfo{
			Author: "Лев Толстой", Series: "Война и мир", Title: "Книга", FileHash: "0123456789abcdef", ISBN: "978-5-373-00001-5",
		},
		"ResponseGroups": []ResponseGroup{{
			Series:   "Война и мир",
			HasLocal: false,
			Books: []ResponseBook{{
				ID: 1, Title: "Том 1", Authors: "Лев Толстой", Series: "Война и мир", SeriesNumber: "1",
				FileType: "fb2", FileSize: 1024, FileHash: "0123456789abcdef", IsLocal: false,
				LocalID: sql.NullInt64{}, ResponderPubkey: "responder",
				I2PAddress: sql.NullString{String: "http://abcdefghijklmnopqrstuvwxyz234567abcdefghijklmnopqrst.b32.i2p/file.fb2", Valid: true},
			}},
		}},
		"NostrRelays":        []string{},
		"NostrRelayStatuses": []nostr.RelayStatus{},
		"I2PReady":           true,
		"I2PState":           "ready",
		"I2PAddress":         "abcdefghijklmnopqrstuvwxyz234567abcdefghijklmnopqrst.b32.i2p",
		"I2PMessage":         "",
		"NostrEnabled":       true,
		"NostrMessage":       "",
		"Success":            false,
		"Query":              "",
	}
	body := renderTemplateForTest(t, tmpl, "request", data)
	for _, want := range []string{"Лев Толстой", "Том 1", "i2p-download-btn", "Новый запрос"} {
		if !strings.Contains(body, want) {
			t.Fatalf("request responses output missing %q", want)
		}
	}
}
