// web/book_detail.go
package web

import (
	"database/sql"
	"fmt"
	"html/template"
	"log"
	"mime"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"turanga/config"
	"turanga/logx"
	"turanga/models"
)

// ShowBookDetailsByHash обрабатывает запросы к странице деталей книги по file_hash
// URL: /book/{file_hash}
func (w *WebInterface) ShowBookDetailsByHash(wr http.ResponseWriter, r *http.Request) {
	// Извлекаем file_hash из URL
	// Ожидаем URL вида /book/abc123def или /book/abc123def/
	path := strings.TrimPrefix(r.URL.Path, "/book/")
	// Удаляем завершающий слэш, если он есть
	path = strings.TrimSuffix(path, "/")

	if path == "" || path == r.URL.Path {
		http.Error(wr, "File hash is required", http.StatusBadRequest)
		return
	}

	// Проверим, что file_hash не пустой и соответствует ожидаемому формату (например, hex)
	// Простая проверка: не пустой и длина == 16 символа
	if len(path) != 16 || !isValidHex(path) { // isValidHex - вспомогательная функция из предыдущего сообщения
		http.Error(wr, "Invalid file hash format", http.StatusBadRequest)
		return
	}

	fileHash := path

	// Найдем книгу по file_hash в базе данных
	var bookID int
	var title, fileType, fileURL sql.NullString
	var over18 sql.NullBool

	query := `
		SELECT id, title, file_type, file_url, over18
		FROM books
		WHERE file_hash = ?
	`
	err := w.db.QueryRow(query, fileHash).Scan(&bookID, &title, &fileType, &fileURL, &over18)
	if err != nil {
		if err == sql.ErrNoRows {
			http.Error(wr, "Book not found", http.StatusNotFound)
		} else {
			log.Printf("Database error getting book by file_hash %s: %v", fileHash, err)
			http.Error(wr, "Database error", http.StatusInternalServerError)
		}
		return
	}

	// Проверяем доступ 18+: авторизованные пользователи и запросы через I2P
	// видят такие книги, остальные — нет.
	if over18.Valid && over18.Bool && !w.isAuthenticated(r) && !isI2PRequest(r) {
		http.Error(wr, "Доступ к этой книге ограничен", http.StatusForbidden)
		return
	}

	// Получаем авторов
	var authors []models.AuthorInfo
	authorRows, err := w.db.Query(`
    	SELECT a.id, a.full_name
    	FROM authors a
    	JOIN book_authors ba ON a.id = ba.author_id
    	WHERE ba.book_id = ?
    	ORDER BY a.last_name_lower, a.full_name_lower
	`, bookID)
	if err == nil {
		defer authorRows.Close()
		for authorRows.Next() {
			var author models.AuthorInfo
			if err := authorRows.Scan(&author.ID, &author.Name); err == nil {
				authors = append(authors, author)
			}
		}
		authorRows.Close()
	}

	// Получаем теги
	var tagsStr sql.NullString
	err = w.db.QueryRow(`
		SELECT GROUP_CONCAT(t.name, ', ')
		FROM book_tags bt
		LEFT JOIN tags t ON bt.tag_id = t.id
		WHERE bt.book_id = ?
	`, bookID).Scan(&tagsStr)
	if err != nil && err != sql.ErrNoRows {
		log.Printf("Database error getting tags for book ID %d: %v", bookID, err)
		// Продолжаем, даже если теги не получены
	}

	// Создаём объект BookWeb
	var b models.BookWeb
	b.ID = bookID
	if title.Valid {
		b.Title = title.String
	}
	if fileHash != "" {
		b.FileHash = fileHash
		b.CoverURL = w.getCoverURLFromFileHash(fileHash, w.config)
		b.Annotation = w.getAnnotationFromFile(bookID, fileHash, w.config)
	}

	// Авторы
	authorsStr, err := w.getAuthorsStringForBook(bookID) // Предполагаем наличие такой вспомогательной функции, как в оригинальном коде
	if err == nil && authorsStr != "" {
		b.AuthorsStr = authorsStr
	} else {
		b.AuthorsStr = "Автор не указан"
	}

	// Серия (если нужно, получить отдельно)
	var series, seriesNumber, isbn, year, publisher sql.NullString
	err = w.db.QueryRow(`
		SELECT series, series_number, isbn, year, publisher
		FROM books
		WHERE id = ?
	`, bookID).Scan(&series, &seriesNumber, &isbn, &year, &publisher)
	if err == nil {
		if series.Valid {
			b.Series = series.String
		}
		if seriesNumber.Valid {
			b.SeriesNumber = seriesNumber.String
		}
		if isbn.Valid {
			b.ISBN = isbn.String
		}
		if year.Valid {
			b.Year = year.String
		}
		if publisher.Valid {
			b.Publisher = publisher.String
		}
	}

	if tagsStr.Valid {
		b.TagsStr = tagsStr.String
	}

	// Файл (скачивание) - формируем URL по file_hash
	if fileURL.Valid && fileType.Valid {
		downloadURL := fmt.Sprintf("/download/%s", fileHash) // <-- Используем file_hash для URL скачивания
		fileWeb := models.BookFileWeb{
			URL:      downloadURL,
			Type:     fileType.String,
			FileHash: fileHash,
		}
		// Попробуем получить размер файла, если возможно
		var fileSize sql.NullInt64
		err = w.db.QueryRow("SELECT file_size FROM books WHERE id = ?", bookID).Scan(&fileSize)
		if err == nil && fileSize.Valid {
			fileWeb.FileSize = fileSize.Int64
		}
		b.Files = append(b.Files, fileWeb)
	}

	i2pStatus := w.getI2PUIStatus()

	// Остальная логика отображения
	isAuthenticated := w.isAuthenticated(r)
	showDirectDownload := isAuthenticated || w.config == nil || w.config.ShowDirectDownloadToUnauth

	data := struct {
		Book               *models.BookWeb
		Authors            []models.AuthorInfo
		IsAuthenticated    bool
		Title              string
		FileType           string
		I2PAddress         string
		I2PEnabled         bool
		I2PReady           bool
		I2PState           string
		I2PMessage         string
		ShowDirectDownload bool
	}{
		Book:               &b,
		Authors:            authors,
		IsAuthenticated:    isAuthenticated,
		Title:              b.Title,
		FileType:           fileType.String, // fileType.Valid уже проверен
		I2PAddress:         i2pStatus.Address,
		I2PEnabled:         i2pStatus.Ready,
		I2PReady:           i2pStatus.Ready,
		I2PState:           i2pStatus.State,
		I2PMessage:         i2pStatus.Message,
		ShowDirectDownload: showDirectDownload,
	}

	// Создаем шаблон и добавляем вспомогательные функции
	tmplPath := filepath.Join(w.rootPath, "web", "templates", "book_detail.html")
	tmpl, err := template.New("book_detail.html").Funcs(template.FuncMap{
		"upper":      strings.ToUpper,
		"split":      strings.Split,
		"trim":       strings.TrimSpace,
		"urlquery":   url.QueryEscape,
		"formatSize": FormatFileSize,
	}).ParseFiles(tmplPath)

	if err != nil {
		log.Printf("Error parsing templates: %v", err)
		http.Error(wr, "Template error", http.StatusInternalServerError)
		return
	}

	wr.Header().Set("Content-Type", "text/html; charset=utf-8")
	if err := tmpl.Execute(wr, data); err != nil {
		log.Printf("Error executing book detail template for file_hash %s: %v", fileHash, err)
		http.Error(wr, "Internal Server Error", http.StatusInternalServerError)
		return
	}
}

// Вспомогательная функция для получения строки авторов, аналогично оригиналу
func (w *WebInterface) getAuthorsStringForBook(bookID int) (string, error) {
	var authorsStr string
	err := w.db.QueryRow(`
		SELECT CASE
			WHEN COUNT(*) > 2 THEN 'коллектив авторов'
			WHEN COUNT(*) = 0 THEN 'Автор не указан'
			ELSE GROUP_CONCAT(a.full_name, ', ')
		END
		FROM book_authors ba
		LEFT JOIN authors a ON ba.author_id = a.id
		WHERE ba.book_id = ?
	`, bookID).Scan(&authorsStr)
	if err != nil {
		return "", err
	}
	return authorsStr, nil
}

// isValidHex проверяет, состоит ли строка только из шестнадцатеричных символов (0-9, a-f, A-F).
func isValidHex(s string) bool {
	for _, r := range s {
		if !((r >= '0' && r <= '9') || (r >= 'a' && r <= 'f') || (r >= 'A' && r <= 'F')) {
			return false
		}
	}
	return true
}

// addTagToBook добавляет тег к книге
func (w *WebInterface) addTagToBook(bookID int, tagName string) error {
	tagName = strings.TrimSpace(tagName)
	if tagName == "" {
		return nil
	}

	// Ограничиваем длину тега
	if len(tagName) > 16 {
		tagName = tagName[:16]
	}

	// Начинаем транзакцию
	tx, err := w.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()

	// Ищем или создаем тег
	var tagID int
	err = tx.QueryRow("SELECT id FROM tags WHERE name = ?", tagName).Scan(&tagID)
	if err != nil {
		if err == sql.ErrNoRows {
			// Создаем новый тег
			result, err := tx.Exec("INSERT INTO tags (name) VALUES (?)", tagName)
			if err != nil {
				return err
			}
			tagID64, err := result.LastInsertId()
			if err != nil {
				return err
			}
			tagID = int(tagID64)
		} else {
			return err
		}
	}

	// Проверяем, есть ли уже такая связь
	var exists int
	err = tx.QueryRow("SELECT COUNT(*) FROM book_tags WHERE book_id = ? AND tag_id = ?", bookID, tagID).Scan(&exists)
	if err != nil {
		return err
	}

	// Если связи нет, создаем её
	if exists == 0 {
		_, err = tx.Exec("INSERT INTO book_tags (book_id, tag_id) VALUES (?, ?)", bookID, tagID)
		if err != nil {
			return err
		}
	}

	return tx.Commit()
}

// removeTagFromBook удаляет тег у книги
func (w *WebInterface) removeTagFromBook(bookID int, tagName string) error {
	tagName = strings.TrimSpace(tagName)
	if tagName == "" {
		return nil
	}

	// Начинаем транзакцию
	tx, err := w.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()

	// Находим ID тега
	var tagID int
	err = tx.QueryRow("SELECT id FROM tags WHERE name = ?", tagName).Scan(&tagID)
	if err != nil {
		if err == sql.ErrNoRows {
			// Тег не найден - ничего не делаем
			return nil
		}
		return err
	}

	// Удаляем связь книга-тег
	_, err = tx.Exec("DELETE FROM book_tags WHERE book_id = ? AND tag_id = ?", bookID, tagID)
	if err != nil {
		return err
	}

	return tx.Commit()
}

// DeleteBookHandler обрабатывает удаление книги
func (w *WebInterface) DeleteBookHandler(wr http.ResponseWriter, r *http.Request) {
	cfg := config.GetConfig()

	// Проверяем аутентификацию
	if !w.isAuthenticated(r) {
		http.Error(wr, "Unauthorized", http.StatusUnauthorized)
		return
	}

	// Извлекаем ID книги из URL
	path := strings.TrimPrefix(r.URL.Path, "/delete/book/")
	if path == "" || path == r.URL.Path {
		http.Error(wr, "Book ID is required", http.StatusBadRequest)
		return
	}
	bookID, err := strconv.Atoi(path)
	if err != nil {
		http.Error(wr, "Invalid book ID", http.StatusBadRequest)
		return
	}

	// Только POST запросы
	if r.Method != http.MethodPost {
		http.Error(wr, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}

	// Получаем информацию о книге перед удалением (для удаления файлов)
	var fileURL, fileHash sql.NullString
	err = w.db.QueryRow("SELECT file_url, file_hash FROM books WHERE id = ?", bookID).Scan(&fileURL, &fileHash)
	if err != nil {
		if err == sql.ErrNoRows {
			http.Error(wr, "Book not found", http.StatusNotFound)
		} else {
			log.Printf("Database error getting book info for ID %d: %v", bookID, err)
			http.Error(wr, "Database error", http.StatusInternalServerError)
		}
		return
	}

	// Начинаем транзакцию
	tx, err := w.db.Begin()
	if err != nil {
		log.Printf("Database error starting transaction for book ID %d: %v", bookID, err)
		http.Error(wr, "Database error", http.StatusInternalServerError)
		return
	}
	defer tx.Rollback()

	// Удаляем запись из базы данных (CASCADE удалит связанные записи)
	_, err = tx.Exec("DELETE FROM books WHERE id = ?", bookID)
	if err != nil {
		log.Printf("Database error deleting book ID %d: %v", bookID, err)
		http.Error(wr, "Database error", http.StatusInternalServerError)
		return
	}

	// Фиксируем транзакцию
	err = tx.Commit()
	if err != nil {
		log.Printf("Database error committing transaction for book ID %d: %v", bookID, err)
		http.Error(wr, "Database error", http.StatusInternalServerError)
		return
	}

	// Удаляем файлы с диска (если они есть)
	if fileURL.Valid && fileURL.String != "" {
		// fileURL теперь содержит абсолютный путь к файлу
		filePath := fileURL.String

		// Проверяем существование файла перед удалением
		if _, err := os.Stat(filePath); err == nil {
			err := os.Remove(filePath)
			if err != nil {
				log.Printf("Error deleting book file %s: %v", filePath, err)
				// Не возвращаем ошибку, просто логируем
			} else {
				log.Printf("Deleted book file: %s", filePath)
			}
		} else if os.IsNotExist(err) {
			logx.DebugfWith(cfg != nil && cfg.Debug, "Book file not found (already deleted): %s", filePath)
		} else {
			log.Printf("Error checking book file %s: %v", filePath, err)
		}
	}

	// Удаляем обложку с диска
	if fileHash.Valid && fileHash.String != "" {
		w.deleteCoverFileByHash(fileHash.String)
	}

	// Удаляем файл аннотации
	if fileHash.Valid && fileHash.String != "" {
		w.deleteAnnotationFileByHash(fileHash.String)
	}

	// Возвращаем успешный ответ и перенаправляем на главную страницу
	http.Redirect(wr, r, "/", http.StatusSeeOther)
}

// deleteCoverFileByHash удаляет файл обложки по хешу
func (w *WebInterface) deleteCoverFileByHash(fileHash string) {
	// Определяем каталог covers в корневой директории приложения
	coversDir := "./covers"
	if w.rootPath != "" {
		coversDir = filepath.Join(w.rootPath, "covers")
	}

	// Возможные расширения обложек
	extensions := []string{".jpg", ".jpeg", ".png", ".gif", ".webp"}

	// Ищем и удаляем файл обложки с любым из расширений
	for _, ext := range extensions {
		coverFileName := fileHash + ext
		coverFilePath := filepath.Join(coversDir, coverFileName)

		if _, err := os.Stat(coverFilePath); err == nil {
			err := os.Remove(coverFilePath)
			if err != nil {
				log.Printf("Error deleting cover file %s: %v", coverFilePath, err)
			} else {
				log.Printf("Deleted cover file: %s", coverFilePath)
			}
		} else if !os.IsNotExist(err) {
			log.Printf("Error checking cover file %s: %v", coverFilePath, err)
		}
	}
}

// deleteAnnotationFileByHash удаляет файл аннотации по хешу
func (w *WebInterface) deleteAnnotationFileByHash(fileHash string) {
	// Определяем каталог notes в корневой директории приложения
	notesDir := "./notes"
	if w.rootPath != "" {
		notesDir = filepath.Join(w.rootPath, "notes")
	}

	// Формируем путь к файлу аннотации
	noteFileName := fileHash + ".txt"
	noteFilePath := filepath.Join(notesDir, noteFileName)

	// Проверяем существование файла перед удалением
	if _, err := os.Stat(noteFilePath); err == nil {
		err := os.Remove(noteFilePath)
		if err != nil {
			log.Printf("Error deleting annotation file %s: %v", noteFilePath, err)
		} else {
			log.Printf("Deleted annotation file: %s", noteFilePath)
		}
	} else if !os.IsNotExist(err) {
		log.Printf("Error checking annotation file %s: %v", noteFilePath, err)
	}
}

// DownloadBookByHashHandler handles requests to download a book by its file hash.
// URL: /download/{file_hash}
func (w *WebInterface) DownloadBookByHashHandler(wr http.ResponseWriter, r *http.Request) {
	// Извлекаем file_hash из URL
	// Ожидаем URL вида /download/abc123def или /download/abc123def/
	path := strings.TrimPrefix(r.URL.Path, "/download/")
	// Удаляем завершающий слэш, если он есть
	path = strings.TrimSuffix(path, "/")

	logx.DebugfWith(w.config != nil && w.config.Debug, "DownloadBookByHashHandler: r.URL.Path = '%s', extracted path = '%s'", r.URL.Path, path)

	if path == "" || path == r.URL.Path {
		http.Error(wr, "File hash is required", http.StatusBadRequest)
		return
	}

	// Проверим, что file_hash не пустой и соответствует ожидаемому формату (например, hex)
	// Простая проверка: не пустой и длина >= 32 символа (например, для SHA256 в hex)
	if len(path) < 16 {
		http.Error(wr, "Invalid file hash", http.StatusBadRequest)
		return
	}

	// Найдем книгу по file_hash в базе данных
	var bookID int
	var title sql.NullString
	var fileURL, fileType, dbFileHash sql.NullString
	var fileSize sql.NullInt64

	query := `
		SELECT id, title, file_url, file_type, file_size, file_hash
		FROM books
		WHERE file_hash = ?
	`
	err := w.db.QueryRow(query, path).Scan(&bookID, &title, &fileURL, &fileType, &fileSize, &dbFileHash) // Используем path как file_hash
	if err != nil {
		if err == sql.ErrNoRows {
			http.Error(wr, "Book not found", http.StatusNotFound)
		} else {
			log.Printf("Database error getting book by file_hash %s: %v", path, err)
			http.Error(wr, "Database error", http.StatusInternalServerError)
		}
		return
	}

	// Проверим, что fileURL и fileType валидны
	if !fileURL.Valid || !fileType.Valid {
		http.Error(wr, "Book metadata incomplete", http.StatusInternalServerError)
		log.Printf("Book with file_hash %s has invalid file_url or file_type", path)
		return
	}

	// Проверим, что файл существует на диске
	filePath := fileURL.String // fileURL.String содержит абсолютный путь
	fileInfo, err := os.Stat(filePath)
	if os.IsNotExist(err) {
		http.Error(wr, "Book file not found on disk", http.StatusNotFound)
		log.Printf("Book file does not exist at path: %s", filePath)
		return
	} else if err != nil {
		log.Printf("Error checking book file %s: %v", filePath, err)
		http.Error(wr, "Internal Server Error", http.StatusInternalServerError)
		return
	}

	// Прямая ссылка на скачивание может быть скрыта для неавторизованных (I2P-ссылки не затрагиваются).
	if w.config != nil && !w.config.ShowDirectDownloadToUnauth && !w.isAuthenticated(r) && !isI2PRequest(r) {
		http.Error(wr, "Forbidden", http.StatusForbidden)
		return
	}

	// Опциональная проверка целостности перед отдачей (выключена по умолчанию).
	if w.config != nil && w.config.VerifyHashOnDownload {
		if fileSize.Valid && fileInfo.Size() != fileSize.Int64 {
			log.Printf("Download integrity check failed for book %d (%s): size mismatch (db=%d, disk=%d)", bookID, path, fileSize.Int64, fileInfo.Size())
			http.Error(wr, "Book file integrity check failed", http.StatusConflict)
			return
		}

		expectedHash := path
		if dbFileHash.Valid && strings.TrimSpace(dbFileHash.String) != "" {
			expectedHash = dbFileHash.String
		}
		actualHash, err := calculateFileHash(filePath)
		if err != nil {
			log.Printf("Download integrity check failed for book %d (%s): cannot calculate hash: %v", bookID, path, err)
			http.Error(wr, "Book file integrity check failed", http.StatusInternalServerError)
			return
		}
		if !strings.EqualFold(actualHash, expectedHash) {
			log.Printf("Download integrity check failed for book %d: hash mismatch (expected=%s, actual=%s)", bookID, expectedHash, actualHash)
			http.Error(wr, "Book file integrity check failed", http.StatusConflict)
			return
		}
	}

	// Установим Content-Disposition для принудительной загрузки
	originalFilename := filepath.Base(filePath)
	if originalFilename == "." || originalFilename == "" {
		// Попробуем сгенерировать имя из хеша и типа файла
		originalFilename = path + "." + strings.ToLower(fileType.String) // Используем path как file_hash
	}
	// mime.FormatMediaType корректно кодирует имена с кириллицей (RFC 5987).
	disposition := mime.FormatMediaType("attachment", map[string]string{"filename": originalFilename})
	if disposition == "" {
		disposition = "attachment"
	}
	wr.Header().Set("Content-Disposition", disposition)
	// Установим Content-Type
	wr.Header().Set("Content-Type", GetMIMEType(fileType.String))
	// Установим Content-Length, если размер известен
	if fileSize.Valid {
		wr.Header().Set("Content-Length", strconv.FormatInt(fileSize.Int64, 10))
	}

	log.Printf("Download: %q file=%q hash=%s size=%d remote=%s", title.String, originalFilename, path, fileInfo.Size(), r.RemoteAddr)

	// Отправим файл
	http.ServeFile(wr, r, filePath)
}

// GetMIMEType возвращает MIME-тип для указанного типа файла.
func GetMIMEType(fileType string) string {
	// Пример сопоставления, расширьте при необходимости
	switch strings.ToLower(fileType) {
	case "epub":
		return "application/epub+zip"
	case "fb2":
		return "application/fb2+xml" // или "text/xml"
	case "pdf":
		return "application/pdf"
	case "mobi":
		return "application/x-mobipocket-ebook"
	case "azw3":
		return "application/vnd.amazon.ebook"
	case "djvu", "djv":
		return "image/vnd.djvu"
	case "txt":
		return "text/plain"
	case "html", "htm":
		return "text/html"
	default:
		return "application/octet-stream" // Тип по умолчанию
	}
}
