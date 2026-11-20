// web/web.go
package web

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"html/template"
	"io"
	"log"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"turanga/config"

	"github.com/cespare/xxhash/v2"
)

// Максимальный размер загружаемой книги — 100MB
const maxFileSize = 100 << 20

// WebInterface представляет веб-интерфейс приложения
type WebInterface struct {
	db              *sql.DB
	config          *config.Config
	appTitle        string
	rootPath        string
	templateCache   *template.Template
	templateOnce    sync.Once
	coverCache      sync.Map // map[string]string
	annotationCache sync.Map // map[string]string

	sessionsMu   sync.Mutex
	sessions     map[string]time.Time
	authMu       sync.Mutex
	authFailures map[string]*authFailure
	rateMu       sync.Mutex
	rateBuckets  map[string]*rateBucket
}

// NewWebInterface создает новый экземпляр WebInterface
func NewWebInterface(database *sql.DB, cfg *config.Config, rootPath, appVersion string) *WebInterface {
	return &WebInterface{
		db:           database,
		config:       cfg,
		appTitle:     appVersion,
		rootPath:     rootPath,
		sessions:     make(map[string]time.Time),
		authFailures: make(map[string]*authFailure),
		rateBuckets:  make(map[string]*rateBucket),
	}
}

// isAuthenticated проверяет, авторизован ли пользователь
func (w *WebInterface) isAuthenticated(r *http.Request) bool {
	// Пока пароль не задан, административный доступ запрещён.
	if w.config == nil || w.config.PasswordHash == "" {
		return false
	}

	cookie, err := r.Cookie(sessionCookieName)
	if err != nil {
		return false
	}

	return w.isSessionValid(cookie.Value)
}

// loadTemplates загружает все шаблоны из файлов
func (w *WebInterface) loadTemplates() (*template.Template, error) {
	var err error
	w.templateOnce.Do(func() {
		// Загружаем базовый шаблон и все остальные
		tmpl := template.New("").Funcs(template.FuncMap{
			"sub":        func(a, b int) int { return a - b },
			"split":      strings.Split,
			"trim":       strings.TrimSpace,
			"urlquery":   url.QueryEscape,
			"upper":      strings.ToUpper,
			"formatSize": FormatFileSize,
		})

		templateFiles := []string{
			filepath.Join(w.rootPath, "web", "templates", "catalog.html"),
			filepath.Join(w.rootPath, "web", "templates", "auth.html"),
			filepath.Join(w.rootPath, "web", "templates", "upload.html"),
			filepath.Join(w.rootPath, "web", "templates", "author.html"),
			filepath.Join(w.rootPath, "web", "templates", "book_detail.html"),
			filepath.Join(w.rootPath, "web", "templates", "series.html"),
			filepath.Join(w.rootPath, "web", "templates", "tag.html"),
		}

		w.templateCache, err = tmpl.ParseFiles(templateFiles...)
	})

	return w.templateCache, err
}

// getAnnotationFromFile для чтения аннотации из файла
func (w *WebInterface) getAnnotationFromFile(bookID int, fileHash string, cfg *config.Config) string {
	// ВСЕГДА ищем аннотации в каталоге 'notes' рядом с исполняемым файлом
	var notesDir string
	if w.rootPath != "" {
		notesDir = filepath.Join(w.rootPath, "notes")
	} else {
		notesDir = "./notes"
	}

	// Формируем путь к файлу аннотации
	noteFileName := fmt.Sprintf("%s.txt", fileHash)
	noteFilePath := filepath.Join(notesDir, noteFileName)

	// Читаем аннотацию из файла
	content, err := os.ReadFile(noteFilePath)
	if err != nil {
		// Файл не найден или ошибка чтения
		if cfg.Debug {
			log.Printf("Аннотация не найдена или ошибка чтения %s: %v", noteFilePath, err)
		}
		return ""
	}

	return string(content) // Явно конвертируем []byte в string
}

// getCoverURLFromFileHash для получения пути к обложке
func (w *WebInterface) getCoverURLFromFileHash(fileHash string, cfg *config.Config) string {
	if fileHash == "" {
		return ""
	}

	// Всегда ищем обложки в каталоге 'covers' рядом с исполняемым файлом
	var coversDir string
	if w.rootPath != "" {
		coversDir = filepath.Join(w.rootPath, "covers")
	} else {
		coversDir = "./covers"
	}

	// Проверяем существование каталога
	if _, err := os.Stat(coversDir); os.IsNotExist(err) {
		// Каталог covers не существует, обложки там точно нет
		// Можно попытаться создать, если это уместно, или просто вернуть ""
		// os.MkdirAll(coversDir, 0755)
		return ""
	} else if err != nil {
		// Другая ошибка доступа
		if cfg.Debug {
			log.Printf("Ошибка проверки каталога обложек %s: %v", coversDir, err)
		}
		return ""
	}

	// Возможные расширения обложек
	extensions := []string{".jpg", ".jpeg", ".png", ".gif", ".webp"}
	// Ищем файл обложки с любым из расширений
	for _, ext := range extensions {
		coverFileName := fileHash + ext
		coverFilePath := filepath.Join(coversDir, coverFileName)
		if _, err := os.Stat(coverFilePath); err == nil {
			// Файл существует, возвращаем URL относительно корня веб-сервера
			return "/covers/" + coverFileName
		}
	}
	// Файл с подходящим именем и расширением не найден
	return ""
}

// calculateFileHash вычисляет xxHash64 файла в том же формате, что и scanner.
func calculateFileHash(filePath string) (string, error) {
	f, err := os.Open(filePath)
	if err != nil {
		return "", err
	}
	defer f.Close()

	h := xxhash.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return fmt.Sprintf("%016x", h.Sum64()), nil
}

// Вспомогательная функция для отправки JSON ответов
func (w *WebInterface) writeJSONResponse(wr http.ResponseWriter, data interface{}) {
	wr.Header().Set("Content-Type", "application/json")
	json.NewEncoder(wr).Encode(data)
}

// GetDB возвращает подключение к базе данных
// Публичный метод для доступа к приватному полю db
func (w *WebInterface) GetDB() *sql.DB {
	return w.db
}

// GetCoverURLFromFileHash публичная обертка для приватного метода
func (w *WebInterface) GetCoverURLFromFileHash(fileHash string) string {
	return w.getCoverURLFromFileHash(fileHash, w.config)
}

// GetAnnotationFromFile публичная обертка для приватного метода
// Используем bookID int64, как в приватном методе
func (w *WebInterface) GetAnnotationFromFile(bookID int, fileHash string) string {
	return w.getAnnotationFromFile(bookID, fileHash, w.config)
}

// InvalidateCoverCache очищает кэш обложек
func (w *WebInterface) InvalidateCoverCache(fileHash string) {
	w.coverCache.Delete(fileHash)
}

// InvalidateAnnotationCache очищает кэш аннотаций
func (w *WebInterface) InvalidateAnnotationCache(bookID int, fileHash string) {
	cacheKey := fmt.Sprintf("%d_%s", bookID, fileHash)
	w.annotationCache.Delete(cacheKey)
}
