// web/upload.go
package web

import (
	"database/sql"
	"fmt"
	"html/template"
	"io"
	"log"
	"mime/multipart"
	"net/http"
	"os"
	"path/filepath"
	"strings"

	"turanga/config"
	"turanga/logx"
	"turanga/scanner"
)

// UploadHandler обрабатывает загрузку файлов
func (w *WebInterface) UploadHandler(wr http.ResponseWriter, r *http.Request) {
	//	log.Printf("UploadHandler called")

	// Проверяем аутентификацию
	if !w.isAuthenticated(r) {
		logx.DebuglnWith(w.config != nil && w.config.Debug, "Upload attempt by unauthorized user")
		http.Error(wr, "Unauthorized", http.StatusUnauthorized)
		return
	}

	if r.Method != http.MethodPost {
		logx.DebugfWith(w.config != nil && w.config.Debug, "Method not allowed: %s", r.Method)
		http.Error(wr, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}

	// Ограничиваем общий размер тела запроса, чтобы число частей не могло
	// быть бесконечным даже до проверки лимита файлов.
	cfg := config.GetConfig()
	r.Body = http.MaxBytesReader(wr, r.Body, maxUploadRequestBody(cfg))

	// Парсим multipart форму
	err := r.ParseMultipartForm(32 << 20) // 32MB max memory
	if err != nil {
		log.Printf("Error parsing multipart form: %v", err)
		http.Error(wr, "Error parsing upload data", http.StatusBadRequest)
		return
	}

	// Обрабатываем загрузку книги
	w.handleBookUpload(wr, r)
}

// UploadBookHandler обрабатывает загрузку книг
func (w *WebInterface) UploadBookHandler(wr http.ResponseWriter, r *http.Request) {
	cfg := config.GetConfig()

	logx.DebugfWith(cfg != nil && cfg.Debug, "UploadBookHandler called: method=%s, path=%s", r.Method, r.URL.Path)

	// Проверяем аутентификацию
	if !w.isAuthenticated(r) {
		logx.DebuglnWith(cfg != nil && cfg.Debug, "Upload attempt by unauthorized user")
		http.Error(wr, "Unauthorized", http.StatusUnauthorized)
		return
	}

	switch r.Method {
	case http.MethodGet:
		// Показываем форму загрузки
		w.showUploadForm(wr, r)
	case http.MethodPost:
		// Обрабатываем загрузку
		w.handleBookUpload(wr, r)
	default:
		logx.DebugfWith(cfg != nil && cfg.Debug, "Method not allowed: %s", r.Method)
		http.Error(wr, "Method not allowed", http.StatusMethodNotAllowed)
	}
}

// showUploadForm показывает форму загрузки книги (содержимое модального окна)
func (w *WebInterface) showUploadForm(wr http.ResponseWriter, r *http.Request) {
	//	log.Printf("Loading upload template from web/templates/upload.html")

	// Загружаем шаблон из файла
	tmplPath := filepath.Join(w.rootPath, "web", "templates", "upload.html")
	tmpl, err := template.New("upload.html").Funcs(template.FuncMap{
		"split":      strings.Split,
		"trim":       strings.TrimSpace,
		"formatSize": FormatFileSize, // Добавлено, на случай если понадобится
	}).ParseFiles(tmplPath)

	if err != nil {
		log.Printf("Error parsing upload template: %v", err)
		http.Error(wr, "Template error: "+err.Error(), http.StatusInternalServerError)
		return
	}

	wr.Header().Set("Content-Type", "text/html; charset=utf-8")
	// Выполняем именованный шаблон "upload"
	if err := tmpl.ExecuteTemplate(wr, "upload", nil); err != nil {
		log.Printf("Error executing upload template: %v", err)
		http.Error(wr, "Internal Server Error: "+err.Error(), http.StatusInternalServerError)
		return
	}

	// log.Printf("Upload form (modal content) rendered successfully")
}

// handleBookUpload обрабатывает загрузку файла книги
func (w *WebInterface) handleBookUpload(wr http.ResponseWriter, r *http.Request) {
	cfg := config.GetConfig()

	//	log.Printf("Starting handleBookUpload")

	// Парсим multipart форму если еще не разобрана
	if r.MultipartForm == nil {
		r.Body = http.MaxBytesReader(wr, r.Body, maxUploadRequestBody(cfg))
		err := r.ParseMultipartForm(32 << 20) // 32MB max memory
		if err != nil {
			log.Printf("Error parsing multipart form: %v", err)
			http.Error(wr, "Error parsing upload data", http.StatusBadRequest)
			return
		}
	}

	// Определяем, есть ли множественные файлы
	var uploadedFiles []*multipart.FileHeader

	// Сначала проверяем множественные файлы (новый формат)
	if bookFiles := r.MultipartForm.File["book_files"]; len(bookFiles) > 0 {
		uploadedFiles = bookFiles
		logx.DebugfWith(cfg != nil && cfg.Debug, "Found %d files in book_files[]", len(bookFiles))
	} else if bookFile := r.MultipartForm.File["book_file"]; len(bookFile) > 0 {
		// Поддержка старого формата для совместимости
		uploadedFiles = bookFile
		logx.DebuglnWith(cfg != nil && cfg.Debug, "Found 1 file in book_file")
	} else {
		logx.DebuglnWith(cfg != nil && cfg.Debug, "No files found in upload")
		http.Error(wr, "No files uploaded", http.StatusBadRequest)
		return
	}

	logx.DebugfWith(cfg != nil && cfg.Debug, "Processing %d uploaded files", len(uploadedFiles))

	maxFiles := cfg.GetMaxUploadFiles()
	if len(uploadedFiles) > maxFiles {
		log.Printf("Upload rejected: %d files in one request, limit is %d", len(uploadedFiles), maxFiles)
		http.Error(wr, fmt.Sprintf("Too many files in one request (max %d)", maxFiles), http.StatusBadRequest)
		return
	}

	successCount := 0
	skippedCount := 0
	errorCount := 0
	var firstError error
	var allWarnings []string

	// Обрабатываем каждый файл
	for i, fileHeader := range uploadedFiles {
		logx.DebugfWith(cfg != nil && cfg.Debug, "Processing file %d: %s (size: %d bytes)", i+1, fileHeader.Filename, fileHeader.Size)

		skipped, warnings, err := w.processUploadedFile(fileHeader)
		allWarnings = append(allWarnings, warnings...)
		if err != nil {
			log.Printf("Error processing book %s: %v", fileHeader.Filename, err)
			errorCount++
			if firstError == nil {
				firstError = fmt.Errorf("error processing book %s: %w", fileHeader.Filename, err)
			}
			continue
		}

		if skipped {
			log.Printf("Skipped duplicate file %s", fileHeader.Filename)
			skippedCount++
			continue
		}

		log.Printf("Successfully processed file %s", fileHeader.Filename)
		successCount++
	}

	// Возвращаем результат
	if errorCount == 0 {
		log.Printf("All %d files uploaded successfully, skipped: %d", successCount, skippedCount)
		message := fmt.Sprintf("Successfully uploaded %d book(s)", successCount)
		if skippedCount > 0 {
			message += fmt.Sprintf(", skipped %d duplicate(s)", skippedCount)
		}
		if len(allWarnings) > 0 {
			message += ". Предупреждения: " + strings.Join(allWarnings, "; ")
		}
		w.writeJSONResponse(wr, map[string]interface{}{
			"success":      true,
			"message":      message,
			"count":        successCount,
			"skippedCount": skippedCount,
		})
	} else {
		log.Printf("Uploaded: %d successful, %d skipped, %d errors", successCount, skippedCount, errorCount)
		errorMessage := fmt.Sprintf("Uploaded: %d successful, %d skipped, %d errors", successCount, skippedCount, errorCount)
		if firstError != nil {
			errorMessage += fmt.Sprintf(". First error: %v", firstError)
		}
		if len(allWarnings) > 0 {
			errorMessage += ". Предупреждения: " + strings.Join(allWarnings, "; ")
		}
		if successCount > 0 || skippedCount > 0 {
			// Частичный успех
			w.writeJSONResponse(wr, map[string]interface{}{
				"success":      true,
				"partial":      true,
				"message":      errorMessage,
				"successCount": successCount,
				"skippedCount": skippedCount,
				"errorCount":   errorCount,
			})
		} else {
			// Полный провал
			http.Error(wr, errorMessage, http.StatusBadRequest)
		}
	}
}

// processUploadedFile сохраняет один загруженный файл во временный файл и
// передаёт его в обработку. Возвращает true, если книга уже есть в библиотеке.
func (w *WebInterface) processUploadedFile(fileHeader *multipart.FileHeader) (bool, []string, error) {
	if fileHeader.Size > maxFileSize {
		return false, nil, fmt.Errorf("file too large")
	}

	if !scanner.IsSupportedBookFile(fileHeader.Filename) {
		return false, nil, fmt.Errorf("unsupported file type")
	}

	file, err := fileHeader.Open()
	if err != nil {
		return false, nil, fmt.Errorf("error opening file: %w", err)
	}
	defer file.Close()

	tempFile, err := os.CreateTemp("", "upload_*_"+filepath.Base(fileHeader.Filename))
	if err != nil {
		return false, nil, fmt.Errorf("error creating temp file: %w", err)
	}
	tempPath := tempFile.Name()
	defer func() {
		tempFile.Close()
		os.Remove(tempPath)
	}()

	if _, err := io.Copy(tempFile, file); err != nil {
		return false, nil, fmt.Errorf("error copying to temp file: %w", err)
	}
	if err := tempFile.Close(); err != nil {
		return false, nil, fmt.Errorf("error closing temp file: %w", err)
	}

	fileInfo, err := os.Stat(tempPath)
	if err != nil {
		return false, nil, fmt.Errorf("error getting file info: %w", err)
	}

	return w.processUploadedBookWithWarnings(tempPath, fileInfo, fileHeader.Filename)
}

// processUploadedBookWithWarnings обрабатывает загруженный файл книги.
// Возвращает true, если книга с таким же содержимым уже есть в библиотеке,
// и список предупреждений, не прервавших импорт.
func (w *WebInterface) processUploadedBookWithWarnings(filePath string, fileInfo os.FileInfo, originalName string) (bool, []string, error) {
	if !scanner.IsSupportedBookFile(originalName) {
		return false, nil, fmt.Errorf("неподдерживаемый формат файла")
	}

	// Проверяем дубликат до копирования в books/, иначе повторная загрузка
	// оставляла бы в каталоге лишний файл.
	fileHash, err := calculateFileHash(filePath)
	if err != nil {
		return false, nil, fmt.Errorf("ошибка вычисления хеша файла: %w", err)
	}
	var existingID int
	err = w.db.QueryRow("SELECT id FROM books WHERE file_hash = ?", fileHash).Scan(&existingID)
	if err == nil {
		log.Printf("Загрузка: книга с хешем %s уже есть в библиотеке (ID %d), пропускаю", fileHash, existingID)
		return true, nil, nil
	}
	if err != sql.ErrNoRows {
		return false, nil, fmt.Errorf("ошибка проверки дубликата: %w", err)
	}

	// Устанавливаем соединение с БД и конфигурацию для scanner
	scanner.SetDB(w.db)
	if w.config != nil {
		scanner.SetConfig(w.config)
	}

	// Определяем каталог books - используем ту же логику, что и в getCoverURLFromFileHash
	var booksDir string
	if w.config != nil && w.config.BooksDir != "" {
		booksDirConfig := w.config.BooksDir
		// Проверяем, является ли путь абсолютным
		if filepath.IsAbs(booksDirConfig) {
			booksDir = booksDirConfig
		} else {
			// BooksDir относительный, пытаемся сделать его абсолютным через rootPath
			if w.rootPath != "" {
				booksDir = filepath.Join(w.rootPath, booksDirConfig)
			} else {
				// rootPath не задан, используем относительный путь как есть
				booksDir = booksDirConfig
			}
		}
	} else if w.rootPath != "" {
		booksDir = filepath.Join(w.rootPath, "books")
	} else {
		booksDir = "./books"
	}

	// Создаем каталог если он не существует
	if err := os.MkdirAll(booksDir, 0755); err != nil {
		return false, nil, fmt.Errorf("ошибка создания каталога books: %w", err)
	}

	// Формируем путь к файлу в каталоге books
	destPath := filepath.Join(booksDir, originalName)

	// Если файл с таким именем уже существует, добавляем суффикс
	if _, err := os.Stat(destPath); err == nil {
		// Файл существует, добавляем суффикс
		ext := filepath.Ext(originalName)
		nameWithoutExt := strings.TrimSuffix(originalName, ext)
		for i := 1; ; i++ {
			newName := fmt.Sprintf("%s_%d%s", nameWithoutExt, i, ext)
			destPath = filepath.Join(booksDir, newName)
			if _, err := os.Stat(destPath); os.IsNotExist(err) {
				break
			}
		}
	}

	// Копируем файл из временного расположения в каталог books
	// Сначала открываем исходный файл
	srcFile, err := os.Open(filePath)
	if err != nil {
		return false, nil, fmt.Errorf("ошибка открытия исходного файла: %w", err)
	}
	defer srcFile.Close()

	// Создаем целевой файл
	destFile, err := os.Create(destPath)
	if err != nil {
		return false, nil, fmt.Errorf("ошибка создания файла в каталоге books: %w", err)
	}
	defer destFile.Close()

	// Копируем содержимое
	_, err = io.Copy(destFile, srcFile)
	if err != nil {
		return false, nil, fmt.Errorf("ошибка копирования файла: %w", err)
	}

	// Теперь обрабатываем файл как обычную книгу из каталога
	// Используем существующую функцию processBookFile из scanner пакета
	destInfo, err := os.Stat(destPath)
	if err != nil {
		return false, nil, fmt.Errorf("ошибка получения информации о файле: %w", err)
	}

	// Получаем абсолютный путь к файлу для сохранения в БД
	absDestPath, err := filepath.Abs(destPath)
	if err != nil {
		// Если не удалось получить абсолютный путь, используем destPath как есть
		absDestPath = destPath
		log.Printf("Warning: Could not get absolute path for %s: %v", destPath, err)
	}

	// Сохраняем абсолютный путь в контексте scanner перед обработкой
	// Это нужно, чтобы scanner мог сохранить правильный путь в БД
	var warnings []string
	warnings, err = scanner.ProcessBookFileWithWarnings(absDestPath, destInfo)
	if err != nil {
		// Если обработка не удалась, удаляем файл
		os.Remove(destPath)
		return false, nil, fmt.Errorf("ошибка обработки файла: %w", err)
	}

	return false, warnings, nil
}

// processUploadedBook — обёртка для вызовов, которым не нужны предупреждения.
func (w *WebInterface) processUploadedBook(filePath string, fileInfo os.FileInfo, originalName string) (bool, error) {
	skipped, _, err := w.processUploadedBookWithWarnings(filePath, fileInfo, originalName)
	return skipped, err
}

// maxUploadRequestBody ограничивает общий размер multipart-запроса.
// Запас нужен на служебные поля формы и заголовки частей.
func maxUploadRequestBody(cfg *config.Config) int64 {
	maxFiles := config.DefaultMaxUploadFiles
	if cfg != nil {
		maxFiles = cfg.GetMaxUploadFiles()
	}
	return int64(maxFiles)*int64(maxFileSize) + int64(16<<20)
}
