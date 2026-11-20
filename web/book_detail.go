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
	"turanga/models"
)

// ShowBookDetailsByHash обрабатывает запросы к странице деталей книги по file_hash
// URL: /book/{file_hash}
func (w *WebInterface) ShowBookDetailsByHash(wr http.ResponseWriter, r *http.Request) {
	// Извлекаем file_hash из URL
	path := strings.TrimPrefix(r.URL.Path, "/book/")
	path = strings.TrimSuffix(path, "/")

	if path == "" || path == r.URL.Path {
		http.Error(wr, "File hash is required", http.StatusBadRequest)
		return
	}

	if len(path) != 16 || !isValidHex(path) {
		http.Error(wr, "Invalid file hash format", http.StatusBadRequest)
		return
	}

	fileHash := path

	// Один JOIN-запрос вместо 4 отдельных
	query := `
		SELECT 
			b.id, b.title, b.file_type, b.file_url, b.file_hash, b.over18,
			b.series, b.series_number, b.isbn, b.year, b.publisher,
			COALESCE(authors.authors_data, '') as authors_data,
			COALESCE(tags.tags_str, '') as tags_str
		FROM books b
		LEFT JOIN (
			SELECT ba.book_id, GROUP_CONCAT(a.id || ':' || a.full_name, '|') as authors_data
			FROM book_authors ba
			JOIN authors a ON ba.author_id = a.id
			GROUP BY ba.book_id
		) authors ON b.id = authors.book_id
		LEFT JOIN (
			SELECT bt.book_id, GROUP_CONCAT(t.name, ', ') as tags_str
			FROM book_tags bt
			JOIN tags t ON bt.tag_id = t.id
			GROUP BY bt.book_id
		) tags ON b.id = tags.book_id
		WHERE b.file_hash = ?
	`

	var bookID int
	var title, fileType, fileURL, series, seriesNumber, isbn, year, publisher sql.NullString
	var over18 sql.NullBool
	var authorsData, tagsStr sql.NullString

	err := w.db.QueryRow(query, fileHash).Scan(
		&bookID, &title, &fileType, &fileURL, &fileHash, &over18,
		&series, &seriesNumber, &isbn, &year, &publisher,
		&authorsData, &tagsStr,
	)
	if err != nil {
		if err == sql.ErrNoRows {
			http.Error(wr, "Book not found", http.StatusNotFound)
		} else {
			log.Printf("Database error getting book by file_hash %s: %v", fileHash, err)
			http.Error(wr, "Database error", http.StatusInternalServerError)
		}
		return
	}

	// Проверяем доступ 18+
	if over18.Valid && over18.Bool && !w.isAuthenticated(r) {
		http.Error(wr, "Доступ к этой книге ограничен", http.StatusForbidden)
		return
	}

	// Парсим авторов из authors_data (формат: "id:name|id:name")
	var authors []models.AuthorInfo
	if authorsData.Valid && authorsData.String != "" {
		for _, authorPair := range strings.Split(authorsData.String, "|") {
			parts := strings.SplitN(authorPair, ":", 2)
			if len(parts) == 2 {
				id, _ := strconv.Atoi(parts[0])
				authors = append(authors, models.AuthorInfo{
					ID:   id,
					Name: parts[1],
				})
			}
		}
	}

	// Создаём объект BookWeb
	var b models.BookWeb
	b.ID = bookID
	if title.Valid {
		b.Title = title.String
	}
	b.FileHash = fileHash
	b.CoverURL = w.getCoverURLFromFileHash(fileHash, w.config)
	b.Annotation = w.getAnnotationFromFile(bookID, fileHash, w.config)

	if over18.Valid {
		b.Over18 = over18.Bool
	} else {
		b.Over18 = false
	}

	// Формируем строку авторов
	if len(authors) > 0 {
		var names []string
		for _, a := range authors {
			names = append(names, a.Name)
		}
		if len(names) > 2 {
			b.AuthorsStr = "коллектив авторов"
		} else {
			b.AuthorsStr = strings.Join(names, ", ")
		}
	} else {
		b.AuthorsStr = "Автор не указан"
	}

	// Заполняем остальные поля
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
	if tagsStr.Valid {
		b.TagsStr = tagsStr.String
	}

	// Файл (скачивание)
	if fileURL.Valid && fileType.Valid {
		downloadURL := fmt.Sprintf("/download/%s", fileHash)
		fileWeb := models.BookFileWeb{
			URL:      downloadURL,
			Type:     fileType.String,
			FileHash: fileHash,
		}
		var fileSize sql.NullInt64
		err = w.db.QueryRow("SELECT file_size FROM books WHERE id = ?", bookID).Scan(&fileSize)
		if err == nil && fileSize.Valid {
			fileWeb.FileSize = fileSize.Int64
		}
		b.Files = append(b.Files, fileWeb)
	}

	// Остальная логика отображения
	data := struct {
		Book            *models.BookWeb
		Authors         []models.AuthorInfo
		IsAuthenticated bool
		Title           string
		FileType        string
	}{
		Book:            &b,
		Authors:         authors,
		IsAuthenticated: w.isAuthenticated(r),
		Title:           b.Title,
		FileType:        fileType.String,
	}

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
				if cfg.Debug {
					log.Printf("Error deleting book file %s: %v", filePath, err)
				}
				// Не возвращаем ошибку, просто логируем
			} else {
				if cfg.Debug {
					log.Printf("Deleted book file: %s", filePath)
				}
			}
		} else if os.IsNotExist(err) {
			if cfg.Debug {
				log.Printf("Book file not found (already deleted): %s", filePath)
			}
		} else {
			if cfg.Debug {
				log.Printf("Error checking book file %s: %v", filePath, err)
			}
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
	cfg := config.GetConfig()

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
				if cfg.Debug {
					log.Printf("Error deleting cover file %s: %v", coverFilePath, err)
				}
			} else {
				if cfg.Debug {
					log.Printf("Deleted cover file: %s", coverFilePath)
				}
			}
		} else if !os.IsNotExist(err) {
			if cfg.Debug {
				log.Printf("Error checking cover file %s: %v", coverFilePath, err)
			}
		}
	}
}

// deleteAnnotationFileByHash удаляет файл аннотации по хешу
func (w *WebInterface) deleteAnnotationFileByHash(fileHash string) {
	cfg := config.GetConfig()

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
			if cfg.Debug {
				log.Printf("Error deleting annotation file %s: %v", noteFilePath, err)
			}
		} else {
			if cfg.Debug {
				log.Printf("Deleted annotation file: %s", noteFilePath)
			}
		}
	} else if !os.IsNotExist(err) {
		if cfg.Debug {
			log.Printf("Error checking annotation file %s: %v", noteFilePath, err)
		}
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

	log.Printf("DownloadBookByHashHandler: r.URL.Path = '%s', extracted path = '%s'", r.URL.Path, path)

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
	var fileURL, fileType sql.NullString
	var fileSize sql.NullInt64

	query := `
		SELECT id, file_url, file_type, file_size
		FROM books
		WHERE file_hash = ?
	`
	err := w.db.QueryRow(query, path).Scan(&bookID, &fileURL, &fileType, &fileSize) // Используем path как file_hash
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
	if _, err := os.Stat(filePath); os.IsNotExist(err) {
		http.Error(wr, "Book file not found on disk", http.StatusNotFound)
		log.Printf("Book file does not exist at path: %s", filePath)
		return
	} else if err != nil {
		log.Printf("Error checking book file %s: %v", filePath, err)
		http.Error(wr, "Internal Server Error", http.StatusInternalServerError)
		return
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
