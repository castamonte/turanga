// web/auth.go
package web

import (
	"crypto/subtle"
	"fmt"
	"html/template"
	"log"
	"net/http"
	"path/filepath"

	"turanga/config"
)

// AuthHandler обрабатывает запросы аутентификации
func (w *WebInterface) AuthHandler(wr http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		if w.isAuthenticated(r) {
			http.Redirect(wr, r, "/", http.StatusSeeOther)
			return
		}
		w.showAuthForm(wr, r, "")
	case http.MethodPost:
		w.checkPassword(wr, r)
	default:
		http.Error(wr, "Method not allowed", http.StatusMethodNotAllowed)
	}
}

// showAuthForm показывает форму входа или первичной настройки пароля.
func (w *WebInterface) showAuthForm(wr http.ResponseWriter, r *http.Request, errorMessage string) {
	setupMode := w.config == nil || w.config.PasswordHash == ""

	// Настройка пароля разрешена только с локального адреса.
	if setupMode && isI2PRequest(r) {
		port := 0
		if w.config != nil {
			port = w.config.Port
		}
		http.Error(wr, "Первичная настройка пароля возможна только локально. Откройте веб-интерфейс по адресу http://127.0.0.1:"+fmt.Sprint(port)+"/auth", http.StatusForbidden)
		return
	}

	data := struct {
		ErrorMessage string
		SetupMode    bool
	}{
		ErrorMessage: errorMessage,
		SetupMode:    setupMode,
	}

	// Загружаем шаблон из файла
	tmplPath := filepath.Join(w.rootPath, "web", "templates", "auth.html")
	tmpl, err := template.New("auth.html").Funcs(template.FuncMap{
		"formatSize": FormatFileSize, // Добавлено, на случай если понадобится
	}).ParseFiles(tmplPath)

	if err != nil {
		log.Printf("Error parsing auth template: %v", err)
		http.Error(wr, "Template error", http.StatusInternalServerError)
		return
	}

	wr.Header().Set("Content-Type", "text/html; charset=utf-8")
	if err := tmpl.ExecuteTemplate(wr, "auth", data); err != nil {
		log.Printf("Error executing auth template: %v", err)
		http.Error(wr, "Internal Server Error", http.StatusInternalServerError)
		return
	}
}

// checkPassword проверяет введенный пароль или задаёт его при первом запуске.
func (w *WebInterface) checkPassword(wr http.ResponseWriter, r *http.Request) {
	if w.config == nil {
		http.Error(wr, "Конфигурация недоступна", http.StatusInternalServerError)
		return
	}

	setupMode := w.config.PasswordHash == ""

	if setupMode && isI2PRequest(r) {
		http.Error(wr, "Первичная настройка пароля возможна только локально", http.StatusForbidden)
		return
	}

	_, authLabel := w.authClientIdentity(r)

	password := r.FormValue("password")
	if password == "" {
		w.showAuthForm(wr, r, "Пароль не может быть пустым")
		return
	}

	// Если хэш пароля еще не установлен, задаём его. Хеш остаётся xxhash64
	// для совместимости с существующими конфигурациями.
	if setupMode {
		if len([]rune(password)) < minPasswordLength {
			w.showAuthForm(wr, r, fmt.Sprintf("Пароль должен содержать не менее %d символов", minPasswordLength))
			return
		}

		w.config.PasswordHash = HashPassword(password)
		if err := w.config.SaveConfig(config.SavePath()); err != nil {
			w.config.PasswordHash = ""
			log.Printf("Error saving config: %v", err)
			w.showAuthForm(wr, r, "Ошибка сохранения конфигурации")
			return
		}

		log.Printf("Auth: пароль администратора установлен (source=%s)", authLabel)
		w.clearAuthFailures(r)
		w.startSession(wr, r)
		return
	}

	// Сравниваем хеши за постоянное время.
	inputHash := HashPassword(password)
	if subtle.ConstantTimeCompare([]byte(inputHash), []byte(w.config.PasswordHash)) != 1 {
		count, blacklisted, _, _ := w.recordAuthFailure(r)
		log.Printf("Auth: неуспешная попытка входа source=%s attempts=%d/%d", authLabel, count, authMaxFailures)
		if blacklisted {
			http.Error(wr, "Forbidden", http.StatusForbidden)
			return
		}
		w.showAuthForm(wr, r, "Неверный пароль")
		return
	}

	log.Printf("Auth: успешный вход source=%s", authLabel)
	w.clearAuthFailures(r)
	w.startSession(wr, r)
}

// LogoutHandler завершает сессию пользователя.
func (w *WebInterface) LogoutHandler(wr http.ResponseWriter, r *http.Request) {
	if cookie, err := r.Cookie(sessionCookieName); err == nil {
		w.destroySession(cookie.Value)
	}
	clearSessionCookies(wr)
	http.Redirect(wr, r, "/", http.StatusSeeOther)
}
