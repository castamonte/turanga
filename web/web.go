// web/web.go
package web

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"html/template"
	"io"
	"log"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"turanga/config"
	"turanga/i2p"
	"turanga/logx"
	"turanga/nostr"
	"turanga/scanner"

	"github.com/cespare/xxhash/v2"
	xproxy "golang.org/x/net/proxy"
)

// Максимальный размер загружаемой книги — 100MB
const maxFileSize = 100 << 20

// WebInterface представляет веб-интерфейс приложения
type WebInterface struct {
	db              *sql.DB
	config          *config.Config
	NostrClient     *nostr.Client
	i2pClient       *i2p.Client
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
func NewWebInterface(database *sql.DB, cfg *config.Config, nc *nostr.Client, i2pc *i2p.Client, rootPath, appVersion string) *WebInterface {
	return &WebInterface{
		db:           database,
		config:       cfg,
		NostrClient:  nc,
		i2pClient:    i2pc,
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
			filepath.Join(w.rootPath, "web", "templates", "request.html"),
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
		logx.DebugfWith(cfg != nil && cfg.Debug, "Аннотация не найдена или ошибка чтения %s: %v", noteFilePath, err)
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
		log.Printf("Ошибка проверки каталога обложек %s: %v", coversDir, err)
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

// RequestBookViaNostrHandler обрабатывает запрос книги через Nostr
func (w *WebInterface) RequestBookViaNostrHandler(wr http.ResponseWriter, r *http.Request) {
	// Проверяем аутентификацию
	if !w.isAuthenticated(r) {
		http.Error(wr, "Unauthorized", http.StatusUnauthorized)
		return
	}

	// Принимаем только POST запросы
	if r.Method != http.MethodPost {
		http.Error(wr, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}

	// Парсим данные формы
	author := strings.TrimSpace(r.FormValue("author"))
	series := strings.TrimSpace(r.FormValue("series"))
	title := strings.TrimSpace(r.FormValue("title"))
	fileHash := strings.TrimSpace(r.FormValue("file_hash"))

	// Базовая валидация (можно расширить)
	if title == "" {
		http.Error(wr, "Название книги обязательно", http.StatusBadRequest)
		return
	}

	// Создаем контекст с таймаутом
	ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
	defer cancel()

	// Публикуем событие запроса через Nostr клиент
	err := w.NostrClient.PublishBookRequestEvent(ctx, author, series, title, fileHash, "")
	if err != nil {
		log.Printf("Ошибка публикации запроса книги через Nostr: %v", err)
		http.Error(wr, "Ошибка отправки запроса в сеть Nostr: "+err.Error(), http.StatusInternalServerError)
		return
	}

	// Отправляем успешный ответ
	wr.Header().Set("Content-Type", "application/json")
	wr.WriteHeader(http.StatusOK)
	json.NewEncoder(wr).Encode(map[string]string{"status": "success", "message": "Запрос успешно отправлен"})
}

// AddToBlacklistHandler обрабатывает добавление записей в чёрный список
func (w *WebInterface) AddToBlacklistHandler(wr http.ResponseWriter, r *http.Request) {
	// Проверяем аутентификацию
	if !w.isAuthenticated(r) {
		http.Error(wr, "Unauthorized", http.StatusUnauthorized)
		return
	}

	// Принимаем только POST запросы
	if r.Method != http.MethodPost {
		http.Error(wr, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}

	// Парсим JSON тело запроса
	var requestData struct {
		FileHash string `json:"file_hash"`
		Pubkey   string `json:"pubkey"`
	}

	if err := json.NewDecoder(r.Body).Decode(&requestData); err != nil {
		w.writeJSONError(wr, "Некорректный JSON в запросе", http.StatusBadRequest)
		return
	}

	requestData.FileHash = strings.TrimSpace(requestData.FileHash)
	requestData.Pubkey = strings.TrimSpace(requestData.Pubkey)

	if requestData.FileHash == "" && requestData.Pubkey == "" {
		w.writeJSONError(wr, "Не указаны file_hash или pubkey для добавления в чёрный список", http.StatusBadRequest)
		return
	}

	// Проверяем, есть ли Nostr клиент
	if w.NostrClient == nil {
		w.writeJSONError(wr, "Nostr-клиент не инициализирован", http.StatusInternalServerError)
		return
	}

	// Получаем чёрный список
	blacklist := w.NostrClient.GetBlacklist()
	if blacklist == nil {
		w.writeJSONError(wr, "Чёрный список недоступен", http.StatusInternalServerError)
		return
	}

	added := make([]string, 0, 2)
	invalid := make([]string, 0, 2)

	if requestData.FileHash != "" {
		if blacklist.AddFileHash(requestData.FileHash) {
			added = append(added, "file_hash")
			log.Printf("file_hash %s добавлен в чёрный список", requestData.FileHash)
		} else {
			invalid = append(invalid, "file_hash (ожидается xxHash64: 16 hex-символов)")
		}
	}

	if requestData.Pubkey != "" {
		if blacklist.AddPubkey(requestData.Pubkey) {
			added = append(added, "pubkey")
			log.Printf("pubkey %s добавлен в чёрный список", requestData.Pubkey)
		} else {
			invalid = append(invalid, "pubkey (ожидается npub или hex, 64 символа)")
		}
	}

	if len(added) == 0 {
		msg := "Не удалось добавить записи в чёрный список: неверный формат."
		if len(invalid) > 0 {
			msg = "Неверный формат: " + strings.Join(invalid, "; ")
		}
		w.writeJSONError(wr, msg, http.StatusBadRequest)
		return
	}

	// Сохраняем чёрный список в файл
	blacklistFile := w.NostrClient.GetBlacklistFile()
	if err := blacklist.SaveToFile(blacklistFile); err != nil {
		log.Printf("Ошибка сохранения чёрного списка: %v", err)
		w.writeJSONError(wr, "Не удалось сохранить чёрный список: "+err.Error(), http.StatusInternalServerError)
		return
	}

	msg := "Добавлено в чёрный список"
	if len(invalid) > 0 {
		msg += " (частично: " + strings.Join(invalid, "; ") + ")"
	}

	// Отправляем успешный ответ
	wr.Header().Set("Content-Type", "application/json")
	json.NewEncoder(wr).Encode(map[string]interface{}{
		"success": true,
		"message": msg,
	})
}

// DownloadBookFromI2PHandler handles the download request from I2P link.
func (w *WebInterface) DownloadBookFromI2PHandler(wr http.ResponseWriter, r *http.Request) {
	cfg := config.GetConfig()

	logx.DebugfWith(cfg != nil && cfg.Debug, "DownloadBookFromI2PHandler called: method=%s, path=%s", r.Method, r.URL.Path)

	// Проверяем аутентификацию
	if !w.isAuthenticated(r) {
		logx.DebuglnWith(cfg != nil && cfg.Debug, "Download from I2P request attempt by unauthorized user")
		w.writeJSONError(wr, "Требуется авторизация", http.StatusUnauthorized)
		return
	}

	// Принимаем только POST запросы
	if r.Method != http.MethodPost {
		logx.DebugfWith(cfg != nil && cfg.Debug, "Method not allowed for download from I2P: %s", r.Method)
		w.writeJSONError(wr, "Метод не поддерживается", http.StatusMethodNotAllowed)
		return
	}

	// Получаем file_hash из формы
	fileHash := r.FormValue("file_hash")
	if fileHash == "" {
		logx.DebuglnWith(cfg != nil && cfg.Debug, "Download from I2P: file_hash is missing in request")
		w.writeJSONError(wr, "Не указан file_hash", http.StatusBadRequest)
		return
	}
	if !isValidFileHash(fileHash) {
		logx.DebugfWith(cfg != nil && cfg.Debug, "Download from I2P: invalid file_hash %q", fileHash)
		w.writeJSONError(wr, "Некорректный file_hash (ожидается 16 hex-символов)", http.StatusBadRequest)
		return
	}

	// --- ИЗМЕНЕНИЕ: Получаем file_type из базы данных nostr_response_books ---
	var fileType string
	err := w.db.QueryRow(`
		SELECT file_type FROM nostr_response_books
		WHERE file_hash = ? AND i2p_address IS NOT NULL AND i2p_address != ''
		LIMIT 1
	`, fileHash).Scan(&fileType)

	if err != nil {
		if err == sql.ErrNoRows {
			log.Printf("Download from I2P: No record found with I2P address and file_type for file_hash %s", fileHash)
			w.writeJSONError(wr, "Источник I2P для этой книги не найден (пир мог стать недоступен или ответ устарел).", http.StatusNotFound)
			return
		}
		log.Printf("Download from I2P: Database error for file_hash %s: %v", fileHash, err)
		w.writeJSONError(wr, "Ошибка базы данных при поиске источника I2P", http.StatusInternalServerError)
		return
	}

	if fileType == "" {
		log.Printf("Download from I2P: Found record for file_hash %s but file_type is empty", fileHash)
		w.writeJSONError(wr, "Источник I2P найден, но тип файла неизвестен — скачать нельзя.", http.StatusUnprocessableEntity)
		return
	}
	// --- КОНЕЦ ИЗМЕНЕНИЯ ---

	// Получаем I2P-ссылку из базы данных, используя file_hash
	var i2pAddress string
	err = w.db.QueryRow(`
		SELECT i2p_address FROM nostr_response_books
		WHERE file_hash = ? AND i2p_address IS NOT NULL AND i2p_address != ''
		LIMIT 1
	`, fileHash).Scan(&i2pAddress)

	if err != nil {
		if err == sql.ErrNoRows {
			log.Printf("Download from I2P: No record found with I2P address for file_hash %s", fileHash)
			w.writeJSONError(wr, "Источник I2P для этой книги не найден (пир мог стать недоступен).", http.StatusNotFound)
			return
		}
		log.Printf("Download from I2P: Database error for file_hash %s: %v", fileHash, err)
		w.writeJSONError(wr, "Ошибка базы данных при поиске источника I2P", http.StatusInternalServerError)
		return
	}

	if i2pAddress == "" {
		log.Printf("Download from I2P: Found record for file_hash %s but I2P address is empty", fileHash)
		w.writeJSONError(wr, "Источник I2P найден, но адрес пуст.", http.StatusUnprocessableEntity)
		return
	}

	// Скачиваем файл, передавая file_type
	downloadedFilePath, err := w.downloadFileFromI2P(i2pAddress, fileHash, fileType) // <-- Передаём fileType
	if err != nil {
		log.Printf("Download from I2P: Failed to download file for hash %s from %s: %v", fileHash, i2pAddress, err)
		w.writeJSONError(wr, "Не удалось скачать файл через I2P: "+err.Error(), http.StatusBadGateway)
		return
	}

	// Регистрируем скачанную книгу в библиотеке
	fileInfo, err := os.Stat(downloadedFilePath)
	if err != nil {
		log.Printf("Download from I2P: Could not stat downloaded file %s: %v", downloadedFilePath, err)
		w.writeJSONError(wr, "Файл скачан, но не удалось получить к нему доступ", http.StatusInternalServerError)
		return
	}

	// Используем вспомогательную функцию из webInterface
	registeredPath, err := w.registerDownloadedBook(downloadedFilePath, fileInfo, fileHash) // fileHash известен
	if err != nil {
		log.Printf("Download from I2P: Failed to register/verify downloaded book %s (hash %s): %v", downloadedFilePath, fileHash, err)
		// Важно: несмотря на ошибку регистрации/проверки, файл физически скачан.
		w.writeJSONError(wr, "Файл скачан, но не удалось подтвердить добавление в библиотеку: "+err.Error(), http.StatusInternalServerError)
		return
	}

	log.Printf("Download from I2P: Successfully downloaded and registered book with hash %s from %s (path: %s)", fileHash, i2pAddress, registeredPath)

	// Отправляем успешный ответ
	wr.Header().Set("Content-Type", "application/json")
	json.NewEncoder(wr).Encode(map[string]interface{}{
		"success":   true,
		"status":    "success",
		"message":   "Книга скачана и добавлена в библиотеку",
		"file_path": registeredPath,
	})
}

// downloadFileFromI2P downloads a file from the given I2P address.
// It uses an HTTP client configured to use the I2P SOCKS proxy.
// fileType is used to determine the file extension.
func (w *WebInterface) downloadFileFromI2P(i2pAddress, expectedFileHash, fileType string) (string, error) {
	cfg := config.GetConfig()

	if !isValidFileHash(expectedFileHash) {
		return "", fmt.Errorf("invalid file hash %q", expectedFileHash)
	}

	// Проверяем формат I2P-адреса (должен быть http://...b32.i2p:port/path)
	u, err := url.Parse(i2pAddress)
	if err != nil {
		return "", fmt.Errorf("invalid I2P address URL: %w", err)
	}

	if u.Scheme != "http" {
		return "", fmt.Errorf("I2P address must use HTTP scheme, got %s", u.Scheme)
	}

	// Проверяем, что хост заканчивается на .b32.i2p
	if !strings.HasSuffix(u.Hostname(), ".b32.i2p") {
		return "", fmt.Errorf("I2P address host must end with .b32.i2p, got %s", u.Hostname())
	}

	// Определяем путь для сохранения файла
	// Используем директорию books из конфига
	booksDir := cfg.GetBooksDirAbs(w.rootPath)
	if booksDir == "" {
		return "", fmt.Errorf("books directory is not set or invalid")
	}

	// Генерируем имя файла из хеша и типа
	ext := getFileExtensionByType(fileType)
	if ext == "" {
		ext = ".bin" // fallback
	}
	filename := fmt.Sprintf("%s%s", expectedFileHash, ext)

	downloadPath := filepath.Join(booksDir, filename)

	// Проверяем, существует ли файл с таким именем и расширением
	if _, err := os.Stat(downloadPath); err == nil {
		// Файл уже существует
		logx.DebugfWith(cfg != nil && cfg.Debug, "Download from I2P: File %s already exists at destination", downloadPath)
		// Проверим, совпадает ли хеш? Пока просто вернём путь.
		return downloadPath, nil
	}

	// Создаём HTTP-клиент, настроенный на прокси I2P (SOCKS5 или HTTP)
	client, err := w.newI2PHTTPClient(cfg)
	if err != nil {
		return "", err
	}

	// Выполняем GET-запрос
	resp, err := client.Get(i2pAddress)
	if err != nil {
		return "", fmt.Errorf("HTTP GET request failed: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("HTTP request returned status code %d", resp.StatusCode)
	}

	if resp.ContentLength > maxFileSize {
		return "", fmt.Errorf("file is too large: %d bytes (max %d)", resp.ContentLength, int64(maxFileSize))
	}

	// Пишем во временный файл, чтобы не оставлять недокачанные книги в библиотеке
	tmpPath := downloadPath + ".part"
	outFile, err := os.Create(tmpPath)
	if err != nil {
		return "", fmt.Errorf("could not create file %s: %w", tmpPath, err)
	}

	written, copyErr := io.Copy(outFile, io.LimitReader(resp.Body, int64(maxFileSize)+1))
	closeErr := outFile.Close()
	if copyErr != nil {
		os.Remove(tmpPath)
		return "", fmt.Errorf("could not write to file %s: %w", tmpPath, copyErr)
	}
	if closeErr != nil {
		os.Remove(tmpPath)
		return "", fmt.Errorf("could not close file %s: %w", tmpPath, closeErr)
	}
	if written > int64(maxFileSize) {
		os.Remove(tmpPath)
		return "", fmt.Errorf("file is too large: more than %d bytes", int64(maxFileSize))
	}

	// Проверяем xxHash, чтобы не принять повреждённый или чужой файл
	if expectedFileHash != "" {
		actualHash, err := calculateFileHash(tmpPath)
		if err != nil {
			os.Remove(tmpPath)
			return "", fmt.Errorf("could not calculate file hash: %w", err)
		}
		if !strings.EqualFold(actualHash, expectedFileHash) {
			os.Remove(tmpPath)
			return "", fmt.Errorf("file hash mismatch: expected %s, got %s", expectedFileHash, actualHash)
		}
	}

	if err := os.Rename(tmpPath, downloadPath); err != nil {
		os.Remove(tmpPath)
		return "", fmt.Errorf("could not move downloaded file to %s: %w", downloadPath, err)
	}

	log.Printf("Download from I2P: File saved to %s", downloadPath)
	return downloadPath, nil
}

// newI2PHTTPClient создаёт HTTP-клиент для запросов через I2P.
// Поддерживает SOCKS5 (по умолчанию) и HTTP-прокси (если задан URL со схемой http).
func (w *WebInterface) newI2PHTTPClient(cfg *config.Config) (*http.Client, error) {
	proxyAddr := strings.TrimSpace(cfg.I2PSocksProxy)
	if proxyAddr == "" {
		proxyAddr = "127.0.0.1:4447"
	}

	transport := &http.Transport{}

	// Если задан URL со схемой, уважаем её; иначе считаем значение SOCKS5-адресом.
	if strings.Contains(proxyAddr, "://") {
		proxyURL, err := url.Parse(proxyAddr)
		if err != nil {
			return nil, fmt.Errorf("invalid I2P proxy URL %q: %w", proxyAddr, err)
		}
		switch strings.ToLower(proxyURL.Scheme) {
		case "http", "https":
			transport.Proxy = http.ProxyURL(proxyURL)
			return &http.Client{
				Transport:     transport,
				Timeout:       300 * time.Second,
				CheckRedirect: checkI2PRedirect,
			}, nil
		case "socks5", "socks5h":
			proxyAddr = proxyURL.Host
		default:
			return nil, fmt.Errorf("unsupported I2P proxy scheme %q", proxyURL.Scheme)
		}
	}

	dialer, err := xproxy.SOCKS5("tcp", proxyAddr, nil, xproxy.Direct)
	if err != nil {
		return nil, fmt.Errorf("could not create SOCKS5 dialer for %s: %w", proxyAddr, err)
	}

	if cd, ok := dialer.(xproxy.ContextDialer); ok {
		transport.DialContext = cd.DialContext
	} else {
		transport.DialContext = func(ctx context.Context, network, addr string) (net.Conn, error) {
			return dialer.Dial(network, addr)
		}
	}

	return &http.Client{
		Transport:     transport,
		Timeout:       300 * time.Second,
		CheckRedirect: checkI2PRedirect,
	}, nil
}

// checkI2PRedirect не позволяет скачиванию уйти за пределы I2P.
func checkI2PRedirect(req *http.Request, via []*http.Request) error {
	if req.URL.Scheme != "http" || !strings.HasSuffix(req.URL.Hostname(), ".b32.i2p") {
		return fmt.Errorf("unsafe redirect to %s", req.URL)
	}
	return nil
}

// isValidFileHash проверяет, что строка похожа на xxHash64 в hex-формате.
func isValidFileHash(hash string) bool {
	if len(hash) != 16 {
		return false
	}
	for _, c := range hash {
		if (c < '0' || c > '9') && (c < 'a' || c > 'f') && (c < 'A' || c > 'F') {
			return false
		}
	}
	return true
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

// Вспомогательная функция для отправки JSON ошибок
func (w *WebInterface) writeJSONError(wr http.ResponseWriter, message string, statusCode int) {
	wr.Header().Set("Content-Type", "application/json")
	wr.WriteHeader(statusCode)
	json.NewEncoder(wr).Encode(map[string]interface{}{
		"success": false,
		"error":   message,
		"message": message,
	})
}

// registerDownloadedBook обрабатывает файл сканером и, если задан ожидаемый хеш,
// выполняет пост-проверку: в библиотеке должна существовать запись с этим хешем
// и доступным файлом на диске (с учётом возможного переименования).
// Возвращает актуальный путь к файлу в библиотеке.
func (w *WebInterface) registerDownloadedBook(filePath string, fileInfo os.FileInfo, expectedFileHash string) (string, error) {
	// Устанавливаем соединение с БД и конфигурацию для scanner
	scanner.SetDB(w.db)
	if w.config != nil {
		scanner.SetConfig(w.config)
	}

	// Обрабатываем файл как обычную книгу
	if err := scanner.ProcessBookFile(filePath, fileInfo); err != nil {
		return "", fmt.Errorf("ошибка обработки файла книги: %w", err)
	}

	// Если ожидаемый хеш не задан, пост-проверка по хешу не выполняется.
	if strings.TrimSpace(expectedFileHash) == "" {
		return filePath, nil
	}

	var dbPath string
	var dbSize sql.NullInt64
	err := w.db.QueryRow(
		`SELECT file_url, file_size FROM books WHERE lower(file_hash) = lower(?)`,
		expectedFileHash,
	).Scan(&dbPath, &dbSize)
	if err != nil {
		if err == sql.ErrNoRows {
			return "", fmt.Errorf("запись с ожидаемым хешем %s не найдена в библиотеке после регистрации", expectedFileHash)
		}
		return "", fmt.Errorf("ошибка проверки записи книги в БД: %w", err)
	}

	if strings.TrimSpace(dbPath) == "" {
		return "", fmt.Errorf("в записи книги с хешем %s отсутствует путь к файлу", expectedFileHash)
	}

	actualInfo, err := os.Stat(dbPath)
	if err != nil {
		return "", fmt.Errorf("файл книги в библиотеке недоступен (%s): %w", dbPath, err)
	}
	if dbSize.Valid && dbSize.Int64 > 0 && actualInfo.Size() != dbSize.Int64 {
		return "", fmt.Errorf("размер файла в библиотеке не совпадает с записью в БД (БД=%d, диск=%d)", dbSize.Int64, actualInfo.Size())
	}

	return dbPath, nil
}

// Вспомогательная функция для определения расширения по типу файла
func getFileExtensionByType(fileType string) string {
	//	log.Printf("getFileExtensionByType called with: '%s'", fileType)
	fileType = strings.ToLower(fileType)

	switch fileType {
	case "epub":
		return ".epub"
	case "fb2":
		return ".fb2"
	case "fb2.zip", "fb2zip":
		return ".fb2.zip"
	case "pdf":
		return ".pdf"
	case "djvu":
		return ".djvu"
	case "mobi":
		return ".mobi"
	case "txt":
		return ".txt"
	case "html":
		return ".html"
	case "zip":
		return ".zip"
	default:
		// Пытаемся угадать по типу
		if strings.Contains(fileType, "fb2.zip") || strings.Contains(fileType, "fb2zip") {
			return ".fb2.zip"
		}
		if strings.Contains(fileType, "epub") {
			return ".epub"
		}
		if strings.Contains(fileType, "pdf") {
			return ".pdf"
		}
		if strings.Contains(fileType, "djvu") {
			return ".djvu"
		}
		return ""
	}
}

// Вспомогательная функция для отправки JSON ответов
func (w *WebInterface) writeJSONResponse(wr http.ResponseWriter, data interface{}) {
	wr.Header().Set("Content-Type", "application/json")
	json.NewEncoder(wr).Encode(data)
}

// nostrRelays возвращает настроенные Nostr-релеи (без пустых значений).
func (w *WebInterface) nostrRelays() []string {
	return w.config.GetNostrRelays()
}

// I2PUIStatus содержит состояние I2P-туннеля для отображения в интерфейсе.
type I2PUIStatus struct {
	Ready   bool
	State   string // ready, building, error, idle, unavailable
	Address string
	Message string
}

// NostrUIStatus содержит состояние Nostr для отображения в интерфейсе.
type NostrUIStatus struct {
	Enabled       bool
	Relays        []string
	RelayStatuses []nostr.RelayStatus
	Connected     int
	Message       string
}

// isI2PAvailable проверяет, доступен ли I2P туннель, созданный через SAM
func (w *WebInterface) isI2PAvailable() bool {
	// Проверим, инициализирован ли клиент
	if w.i2pClient == nil {
		logx.DebuglnWith(w.config != nil && w.config.Debug, "I2P client is nil")
		return false
	}

	// Проверим, готов ли туннель (адрес доступен)
	isReady := w.i2pClient.IsAvailable()
	if !isReady {
		logx.DebuglnWith(w.config != nil && w.config.Debug, "I2P tunnel is not ready or address is not available")
	}
	return isReady
}

// getI2PUIStatus возвращает состояние I2P-туннеля для UI и подсказок пользователю.
func (w *WebInterface) getI2PUIStatus() I2PUIStatus {
	if w.i2pClient == nil {
		return I2PUIStatus{
			Ready:   false,
			State:   "unavailable",
			Message: "I2P-клиент не инициализирован.",
		}
	}

	state, address, errMsg := w.i2pClient.GetStatus()
	status := I2PUIStatus{
		State:   state,
		Address: address,
	}

	switch state {
	case "ready":
		if address == "" {
			if addr, err := w.i2pClient.GetTunnelAddress(); err == nil {
				status.Address = addr
			}
		}
		status.Ready = status.Address != ""
		if status.Ready {
			status.Message = "I2P-туннель готов."
		} else {
			status.Ready = false
			status.State = "building"
			status.Message = "I2P-туннель запускается, адрес пока недоступен."
		}
	case "building":
		status.Message = "I2P-туннель строится (подключение к SAM/сети I2P). Это может занять несколько минут."
	case "error":
		if errMsg != "" {
			status.Message = "Ошибка SAM/I2P: " + errMsg
		} else {
			status.Message = "Ошибка SAM/I2P при создании туннеля. Проверьте, запущен ли i2pd и доступен ли SAM (обычно 127.0.0.1:7656)."
		}
	default:
		status.State = "idle"
		status.Message = "I2P-туннель ещё не запущен."
	}

	return status
}

// getNostrUIStatus возвращает состояние Nostr и список релеев для отображения в UI.
func (w *WebInterface) getNostrUIStatus() NostrUIStatus {
	if w.NostrClient == nil || !w.NostrClient.IsEnabled() {
		return NostrUIStatus{
			Enabled: false,
			Message: "Nostr отключён или не настроен.",
		}
	}

	relays := w.nostrRelays()
	status := NostrUIStatus{
		Enabled: true,
		Relays:  relays,
	}

	statusMap := make(map[string]nostr.RelayStatus)
	for _, st := range w.NostrClient.GetRelayStatuses() {
		statusMap[st.URL] = st
	}

	// Если подписка ещё не успела обновить статусы, показываем настроенные релеи как "ожидание".
	for _, r := range relays {
		if st, ok := statusMap[r]; ok {
			status.RelayStatuses = append(status.RelayStatuses, st)
			if st.Status == "connected" {
				status.Connected++
			}
		} else {
			status.RelayStatuses = append(status.RelayStatuses, nostr.RelayStatus{
				URL:     r,
				Status:  "configured",
				Message: "Ожидание подключения...",
			})
		}
	}
	// Добавим статусы релеев, о которых знаем, но которых нет в конфиге (на всякий случай).
	for url, st := range statusMap {
		found := false
		for _, r := range relays {
			if r == url {
				found = true
				break
			}
		}
		if !found {
			status.RelayStatuses = append(status.RelayStatuses, st)
			if st.Status == "connected" {
				status.Connected++
			}
		}
	}

	total := len(status.RelayStatuses)
	if len(relays) == 0 {
		status.Message = "Nostr включён, но релеи не настроены (в turanga.conf: nostr_relays). Ответы могут не приходить."
	} else if total == 0 {
		status.Message = "Nostr включён. Состояние релеев пока неизвестно."
	} else if status.Connected == 0 {
		status.Message = fmt.Sprintf("Nostr включён, но нет подключённых релеев (0/%d). Идёт подключение/переподключение; ответы могут не приходить.", total)
	} else if status.Connected < total {
		status.Message = fmt.Sprintf("Nostr включён: подключено релеев %d из %d. Ответы могут приходить с задержкой.", status.Connected, total)
	} else {
		status.Message = fmt.Sprintf("Nostr включён: подключены все релеи (%d). Ответы могут приходить с задержкой.", total)
	}

	return status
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
