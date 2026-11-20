// web/web.go
package web

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"html/template"
	"log"
	"net/http"
	"net/url"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"turanga/config"
	"turanga/logx"
	"turanga/models"
	"turanga/scanner"
)

// ShowWebInterface обрабатывает запросы к главной странице
func (w *WebInterface) ShowWebInterface(wr http.ResponseWriter, r *http.Request, cfg *config.Config) {

	var totalBooks int
	var rows *sql.Rows
	var err error

	// Получаем параметры пагинации и поиска из URL
	queryStr := r.URL.Query().Get("q") // <-- Получаем поисковый запрос
	revisionSuccess := r.URL.Query().Get("revision") == "1"

	page, perPage := parsePageParams(r, w.paginationConfigPerPage())

	// Обычная страница использует page/per_page, кнопка «Ещё» запрашивает
	// фрагмент с явными offset/limit и добавляет книги к уже показанным.
	offset, limit, isFragment := parseCatalogRange(r, page, perPage)

	// Определяем, авторизован ли пользователь для фильтрации по over18
	isAuthenticated := w.isAuthenticated(r)

	// Очищаем и подготавливаем поисковый запрос; "18+" — служебный маркер.
	cleanQuery, adultOnly := ParseCatalogSearch(strings.TrimSpace(queryStr))
	// Книги 18+ доступны авторизованным пользователям и запросам через I2P.
	adultVisible := isAuthenticated || isI2PRequest(r)

	if queryStr != "" && (cleanQuery != "" || adultOnly) {
		// Используем lower-версию поискового запроса для поиска
		lowerQuery := strings.ToLower(cleanQuery)

		// Формируем базовую часть WHERE для поиска с использованием lower-полей
		searchCondition := `
		(b.title_lower LIKE ? OR
		 IFNULL(b.series_lower, '') LIKE ? OR
		 EXISTS (
			SELECT 1 FROM book_authors ba
			JOIN authors a ON ba.author_id = a.id
			WHERE ba.book_id = b.id AND a.full_name_lower LIKE ?
		 ) OR
		 EXISTS (
			SELECT 1 FROM book_tags bt
			JOIN tags t ON bt.tag_id = t.id
			WHERE bt.book_id = b.id AND t.name LIKE ? COLLATE ICU_NOCASE
		 ))
	`
		searchArgs := func() []interface{} {
			return []interface{}{"%" + lowerQuery + "%", "%" + lowerQuery + "%", "%" + lowerQuery + "%", "%" + cleanQuery + "%"}
		}

		// Формируем полный WHERE и аргументы в зависимости от доступа к 18+
		var fullWhereCondition string
		var argsCount []interface{}
		var argsSelect []interface{}

		switch {
		case adultOnly && !adultVisible:
			// Вне I2P неавторизованным пользователям книги 18+ не видны.
			fullWhereCondition = "WHERE 1 = 0"
		case adultOnly && cleanQuery == "":
			// Один маркер "18+" — показываем все книги с ограничением.
			fullWhereCondition = "WHERE IFNULL(b.over18, 0) = 1"
		case adultOnly:
			fullWhereCondition = "WHERE (" + searchCondition + ") AND IFNULL(b.over18, 0) = 1"
			argsCount = searchArgs()
			argsSelect = searchArgs()
		case isAuthenticated:
			fullWhereCondition = "WHERE " + searchCondition
			argsCount = searchArgs()
			argsSelect = searchArgs()
		default:
			fullWhereCondition = "WHERE (" + searchCondition + ") AND IFNULL(b.over18, 0) = 0"
			argsCount = searchArgs()
			argsSelect = searchArgs()
		}

		// Запрос для подсчета общего количества найденных книг
		countQuery := fmt.Sprintf(`
		SELECT COUNT(*)
		FROM books b
		%s
	`, fullWhereCondition)

		err = w.db.QueryRow(countQuery, argsCount...).Scan(&totalBooks)
		if err != nil {
			log.Printf("Database error getting total books count with query '%s': %v", queryStr, err)
			logx.DebugfWith(cfg != nil && cfg.Debug, "Count query: %s", countQuery)
			logx.DebugfWith(cfg != nil && cfg.Debug, "Count args: %v", argsCount)
			http.Error(wr, "Database error", http.StatusInternalServerError)
			return
		}
		if !isFragment {
			page, offset = clampPage(page, perPage, totalBooks)
		}

		//		log.Printf("Found %d books for query '%s'", totalBooks, cleanQuery)

		// Дополнительная диагностика - проверим отдельно каждое условие поиска
		if totalBooks == 0 && cleanQuery != "" {
			var titleCount, seriesCount, authorCount, tagCount int
			searchPatternLower := "%" + lowerQuery + "%"
			searchPatternOriginal := "%" + cleanQuery + "%"

			// Проверка поиска по названию
			w.db.QueryRow("SELECT COUNT(*) FROM books WHERE title_lower LIKE ?", searchPatternLower).Scan(&titleCount)
			//			log.Printf("Title matches: %d", titleCount)

			// Проверка поиска по серии
			w.db.QueryRow("SELECT COUNT(*) FROM books WHERE IFNULL(series_lower, '') LIKE ?", searchPatternLower).Scan(&seriesCount)
			//			log.Printf("Series matches: %d", seriesCount)

			// Проверка поиска по авторам
			w.db.QueryRow(`SELECT COUNT(DISTINCT b.id) FROM books b
			JOIN book_authors ba ON ba.book_id = b.id
			JOIN authors a ON ba.author_id = a.id
			WHERE a.full_name_lower LIKE ?`, searchPatternLower).Scan(&authorCount)
			//			log.Printf("Author matches: %d", authorCount)

			// Проверка поиска по тегам (оставляем COLLATE ICU_NOCASE, т.к. теги не имеют lower-полей)
			w.db.QueryRow(`SELECT COUNT(DISTINCT b.id) FROM books b
			JOIN book_tags bt ON bt.book_id = b.id
			JOIN tags t ON bt.tag_id = t.id
			WHERE t.name LIKE ? COLLATE ICU_NOCASE`, searchPatternOriginal).Scan(&tagCount)
			// log.Printf("Tag matches: %d", tagCount)

		}

		// Запрос для выборки найденных книг
		selectQuery := fmt.Sprintf(`
		SELECT b.id, b.title, b.file_type, b.file_hash, b.over18,
			(SELECT CASE
				WHEN COUNT(*) > 2 THEN 'коллектив авторов'
				WHEN COUNT(*) = 0 THEN 'Автор не указан'
				ELSE GROUP_CONCAT(a.full_name, ', ')
			END
			FROM book_authors ba
			LEFT JOIN authors a ON ba.author_id = a.id
			WHERE ba.book_id = b.id) as authors_str,
			(SELECT GROUP_CONCAT(t.name, ', ')
			FROM book_tags bt
			LEFT JOIN tags t ON bt.tag_id = t.id
			WHERE bt.book_id = b.id) as tags_str
		FROM books b
		%s
		GROUP BY b.id, b.title, b.file_type, b.file_hash, b.over18
		ORDER BY b.id DESC
		LIMIT ? OFFSET ?
	`, fullWhereCondition)

		// Добавляем аргументы пагинации в конец списка аргументов для выборки
		argsSelect = append(argsSelect, limit, offset)

		rows, err = w.db.Query(selectQuery, argsSelect...)
		if err != nil {
			log.Printf("Database error getting books with query '%s': %v", queryStr, err)
			logx.DebugfWith(cfg != nil && cfg.Debug, "Select query: %s", selectQuery)
			logx.DebugfWith(cfg != nil && cfg.Debug, "Select args: %v", argsSelect)
			http.Error(wr, "Database error", http.StatusInternalServerError)
			return
		}

	} else {
		// --- ЛОГИКА БЕЗ ПОИСКА ---
		if isAuthenticated {
			// Авторизованные пользователи видят все книги
			err = w.db.QueryRow("SELECT COUNT(*) FROM books").Scan(&totalBooks)
			if err != nil {
				log.Printf("Database error getting total books count: %v", err)
				http.Error(wr, "Database error", http.StatusInternalServerError)
				return
			}
			if !isFragment {
				page, offset = clampPage(page, perPage, totalBooks)
			}

			rows, err = w.db.Query(`
			SELECT b.id, b.title, b.file_type, b.file_hash, b.over18,
				(SELECT CASE
					WHEN COUNT(*) > 2 THEN 'коллектив авторов'
					WHEN COUNT(*) = 0 THEN 'Автор не указан'
					ELSE GROUP_CONCAT(a.full_name, ', ')
				END
				FROM book_authors ba
				LEFT JOIN authors a ON ba.author_id = a.id
				WHERE ba.book_id = b.id) as authors_str,
				(SELECT GROUP_CONCAT(t.name, ', ')
				FROM book_tags bt
				LEFT JOIN tags t ON bt.tag_id = t.id
				WHERE bt.book_id = b.id) as tags_str
			FROM books b
			GROUP BY b.id, b.title, b.file_type, b.file_hash, b.over18
			ORDER BY b.id DESC
			LIMIT ? OFFSET ?`, limit, offset)
			if err != nil {
				log.Printf("Database error getting books: %v", err)
				http.Error(wr, "Database error", http.StatusInternalServerError)
				return
			}
		} else {
			// Неавторизованные пользователи не видят книги 18+
			err = w.db.QueryRow("SELECT COUNT(*) FROM books WHERE over18 = 0 OR over18 IS NULL").Scan(&totalBooks)
			if err != nil {
				log.Printf("Database error getting total books count (non-auth): %v", err)
				http.Error(wr, "Database error", http.StatusInternalServerError)
				return
			}
			if !isFragment {
				page, offset = clampPage(page, perPage, totalBooks)
			}

			rows, err = w.db.Query(`
			SELECT b.id, b.title, b.file_type, b.file_hash, b.over18,
				(SELECT CASE
					WHEN COUNT(*) > 2 THEN 'коллектив авторов'
					WHEN COUNT(*) = 0 THEN 'Автор не указан'
					ELSE GROUP_CONCAT(a.full_name, ', ')
				END
				FROM book_authors ba
				LEFT JOIN authors a ON ba.author_id = a.id
				WHERE ba.book_id = b.id) as authors_str,
				(SELECT GROUP_CONCAT(t.name, ', ')
				FROM book_tags bt
				LEFT JOIN tags t ON bt.tag_id = t.id
				WHERE bt.book_id = b.id) as tags_str
			FROM books b
			WHERE b.over18 = 0 OR b.over18 IS NULL
			GROUP BY b.id, b.title, b.file_type, b.file_hash, b.over18
			ORDER BY b.id DESC
			LIMIT ? OFFSET ?`, limit, offset)
			if err != nil {
				log.Printf("Database error getting books (non-auth): %v", err)
				http.Error(wr, "Database error", http.StatusInternalServerError)
				return
			}
		}
	}

	defer rows.Close()

	var books []models.BookWeb
	for rows.Next() {
		var b models.BookWeb

		var fileType, fileHash, tagsStr sql.NullString
		var authorsStr string
		var over18 sql.NullBool

		err := rows.Scan(&b.ID, &b.Title, &fileType, &fileHash, &over18, &authorsStr, &tagsStr)
		if err != nil {
			log.Printf("Error scanning book row: %v", err)
			continue
		}

		// Обработка полученных данных:
		if fileType.Valid {
			b.FileType = fileType.String
		}
		if fileHash.Valid {
			b.FileHash = fileHash.String
			// Получаем путь к обложке по хешу
			b.CoverURL = w.getCoverURLFromFileHash(fileHash.String, w.config)
		} else {
			b.CoverURL = ""
		}
		if over18.Valid {
			b.Over18 = over18.Bool
		}
		if tagsStr.Valid {
			b.TagsStr = tagsStr.String
		}
		if authorsStr != "" {
			b.AuthorsStr = authorsStr
		} else {
			b.AuthorsStr = "Автор не указан"
		}
		books = append(books, b)
	}
	// Проверяем ошибку после итерации
	if err = rows.Err(); err != nil {
		log.Printf("Error iterating book rows: %v", err)
		http.Error(wr, "Database error", http.StatusInternalServerError)
		return
	}

	// Кнопка «Ещё» получает только карточки книг, без всей страницы.
	if isFragment {
		blockPath := filepath.Join(w.rootPath, "web", "templates", "catalog.html")
		blockTmpl, err := template.New("catalog.html").Funcs(template.FuncMap{
			"split": strings.Split,
			"trim":  strings.TrimSpace,
		}).ParseFiles(blockPath)
		if err != nil {
			log.Printf("Error parsing catalog items template: %v", err)
			http.Error(wr, "Template error", http.StatusInternalServerError)
			return
		}
		wr.Header().Set("Content-Type", "text/html; charset=utf-8")
		wr.Header().Set("X-Turanga-Catalog-Fragment", "1")
		wr.Header().Set("Cache-Control", "no-store")
		if err := blockTmpl.ExecuteTemplate(wr, "catalog_items", books); err != nil {
			log.Printf("Error executing catalog items template: %v", err)
			return
		}
		return
	}

	// Вычисляем общее количество страниц
	totalPages := (totalBooks + perPage - 1) / perPage // Округление вверх
	if totalPages == 0 {
		totalPages = 1 // Хотя бы одна страница должна быть
	}

	// Определяем диапазон страниц для отображения в пагинации (например, 5 страниц вокруг текущей)
	pageRange := 5
	startPage := page - pageRange/2
	if startPage < 1 {
		startPage = 1
	}
	endPage := startPage + pageRange - 1
	if endPage > totalPages {
		endPage = totalPages
		startPage = endPage - pageRange + 1
		if startPage < 1 {
			startPage = 1
		}
	}

	i2pStatus := w.getI2PUIStatus()
	nostrStatus := w.getNostrUIStatus()

	// Подготавливаем данные для шаблона, включая данные пагинации
	data := struct {
		Books           []models.BookWeb
		CurrentPage     int
		TotalItems      int
		PerPage         int
		TotalPages      int
		StartPage       int
		EndPage         int
		PageNumbers     []int
		PrevPage        int
		NextPage        int
		IsAuthenticated bool
		CatalogTitle    string
		Query           string
		AppTitle        string
		RevisionSuccess bool
		NostrEnabled    bool
		I2PEnabled      bool
		I2PReady        bool
		I2PState        string
		I2PAddress      string
		I2PMessage      string
		NostrRelays     []string
		NostrMessage    string
	}{
		Books:           books,
		CurrentPage:     page,
		TotalItems:      totalBooks,
		PerPage:         perPage,
		TotalPages:      totalPages,
		StartPage:       startPage,
		EndPage:         endPage,
		PrevPage:        page - 1,
		NextPage:        page + 1,
		IsAuthenticated: w.isAuthenticated(r),
		CatalogTitle:    w.config.GetCatalogTitle(),
		Query:           queryStr,
		AppTitle:        w.appTitle,
		RevisionSuccess: revisionSuccess,
		NostrEnabled:    nostrStatus.Enabled,
		I2PEnabled:      i2pStatus.Ready,
		I2PReady:        i2pStatus.Ready,
		I2PState:        i2pStatus.State,
		I2PAddress:      i2pStatus.Address,
		I2PMessage:      i2pStatus.Message,
		NostrRelays:     nostrStatus.Relays,
		NostrMessage:    nostrStatus.Message,
	}

	// Генерируем список номеров страниц для отображения
	for i := startPage; i <= endPage; i++ {
		data.PageNumbers = append(data.PageNumbers, i)
	}

	// Загружаем шаблон из файла
	tmplPath := filepath.Join(w.rootPath, "web", "templates", "catalog.html")
	tmpl, err := template.New("catalog.html").Funcs(template.FuncMap{
		"sub":        func(a, b int) int { return a - b },
		"split":      strings.Split,
		"trim":       strings.TrimSpace,
		"urlquery":   url.QueryEscape,
		"formatSize": FormatFileSize,
	}).ParseFiles(tmplPath)

	if err != nil {
		log.Printf("Error parsing template: %v", err)
		http.Error(wr, "Template error", http.StatusInternalServerError)
		return
	}

	// Выполняем шаблон и записываем результат
	wr.Header().Set("Content-Type", "text/html; charset=utf-8")
	if err := tmpl.ExecuteTemplate(wr, "catalog", data); err != nil {
		log.Printf("Error executing template: %v", err)
		http.Error(wr, "Internal Server Error", http.StatusInternalServerError)
		return
	}
	logx.DebugfWith(cfg != nil && cfg.Debug, "Отображено %d книг на странице %d из %d (Поиск: '%s')", len(books), page, totalPages, queryStr)
}

// RevisionHandler обрабатывает запрос на полную ревизию библиотеки
func (w *WebInterface) RevisionHandler(wr http.ResponseWriter, r *http.Request) {
	cfg := config.GetConfig()

	logx.DebuglnWith(cfg != nil && cfg.Debug, "RevisionHandler: Начало обработки запроса")

	// Проверяем аутентификацию
	if !w.isAuthenticated(r) {
		logx.DebuglnWith(cfg != nil && cfg.Debug, "RevisionHandler: Пользователь не аутентифицирован")
		http.Error(wr, "Unauthorized", http.StatusUnauthorized)
		return
	}

	if r.Method != http.MethodPost {
		logx.DebugfWith(cfg != nil && cfg.Debug, "RevisionHandler: Неверный метод %s", r.Method)
		http.Error(wr, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}

	logx.DebuglnWith(cfg != nil && cfg.Debug, "RevisionHandler: Пользователь аутентифицирован, метод POST")

	// Передаем DB и конфигурацию в scanner
	scanner.SetDB(w.db)
	if w.config != nil {
		scanner.SetConfig(w.config)
		logx.DebuglnWith(cfg != nil && cfg.Debug, "RevisionHandler: Конфигурация и БД переданы в scanner")
	} else {
		log.Println("RevisionHandler: Предупреждение - конфигурация не установлена")
	}

	// Критическая проверка доступа к БД
	var dummy int
	err := w.db.QueryRow("SELECT 1").Scan(&dummy)
	if err != nil {
		log.Printf("RevisionHandler: Критическая ошибка доступа к БД: %v", err)
		http.Error(wr, "Критическая ошибка: невозможно получить доступ к базе данных", http.StatusInternalServerError)
		return
	}
	//	log.Println("RevisionHandler: Доступ к БД подтвержден")

	// Сбрасываем прогресс перед началом
	ResetRevisionProgress()

	// Отправляем ответ клиенту немедленно
	wr.Header().Set("Content-Type", "application/json")
	wr.WriteHeader(http.StatusOK)
	json.NewEncoder(wr).Encode(map[string]interface{}{
		"success": true,
		"message": "Ревизия начата. Пожалуйста, подождите завершения операции.",
		"status":  "started",
	})

	logx.DebuglnWith(cfg != nil && cfg.Debug, "RevisionHandler: Отправлен ответ 200 OK клиенту")

	// --- АСИНХРОННОЕ ВЫПОЛНЕНИЕ РЕВИЗИИ ---
	go func() {
		logPrefix := "[Асинхронная ревизия]"
		logx.DebugfWith(cfg != nil && cfg.Debug, "%s Начинаем полную ревизию библиотеки в фоновом режиме...", logPrefix)

		// Определяем операции с весами для прогресса
		operations := []struct {
			name   string
			fn     func() error
			weight int // вес операции в процентах
		}{
			{"Заполнение недостающих полей поиска", scanner.FillMissingLowercaseFields, 2},   // 1. Сначала заполняем пустые поля
			{"Нормализация авторов и серий", scanner.NormalizeAuthorsAndSeries, 2},           // 2. Приводим имена к единому виду, объединяем дубликатов
			{"Очистка отсутствующих файлов", scanner.CleanupMissingFiles, 2},                 // 3. Удаляем записи для *отсутствующих* файлов из БД
			{"Сканирование каталога книг", scanner.ScanBooksDirectory, 74},                   // 4. Находим *новые* файлы, добавляем в БД
			{"Переименование книг по конфигурации", scanner.RenameBooksAccordingToConfig, 2}, // 5. Переименовываем файлы *и обновляем БД*
			{"Очистка неиспользуемых данных", scanner.CleanupOrphanedData, 2},                // 6. Удаляем неиспользуемых авторов/тегов (после переименования)
			{"Очистка данных nostr", w.cleanupAllNostrData, 2},                               // 7. Очистка Nostr
			{"Создание недостающих обложек", scanner.GenerateMissingCovers, 5},               // 8. Создаём обложки
			{"Создание недостающих аннотаций", scanner.GenerateMissingAnnotations, 2},        // 9. Создаём аннотации
			{"Очистка лишних файлов в каталоге", scanner.CleanupExtraFiles, 2},               // 10. Удаляем файлы, не связанные с БД
		}

		totalWeight := 0
		for _, op := range operations {
			totalWeight += op.weight
		}

		currentProgress := 0
		SetRevisionProgress(currentProgress, "Начало ревизии...")

		for i, op := range operations {
			logx.DebugfWith(cfg != nil && cfg.Debug, "%s Выполняем: %s (%d/%d)", logPrefix, op.name, i+1, len(operations))
			SetRevisionProgress(currentProgress, fmt.Sprintf("Выполняем: %s", op.name))

			err := op.fn()
			if err != nil {
				log.Printf("%s Ошибка при выполнении '%s': %v", logPrefix, op.name, err)
				SetRevisionProgress(currentProgress, fmt.Sprintf("Ошибка: %s - %v", op.name, err))
				// Продолжаем выполнение других шагов
			} else {
				log.Printf("%s Успешно завершено: %s", logPrefix, op.name)
			}

			// Обновляем прогресс
			currentProgress += op.weight
			if currentProgress > 100 {
				currentProgress = 100
			}
			SetRevisionProgress(currentProgress, fmt.Sprintf("Завершено: %s", op.name))
		}

		SetRevisionCompleted()
		log.Printf("%s Полная ревизия завершена!", logPrefix)
	}()
}

// ProgressHandler возвращает текущий прогресс ревизии
func (w *WebInterface) ProgressHandler(wr http.ResponseWriter, r *http.Request) {
	wr.Header().Set("Content-Type", "application/json")
	progress := GetRevisionProgress()
	json.NewEncoder(wr).Encode(progress)
}

// Для ревизии библиотеки
type RevisionProgress struct {
	mu       sync.RWMutex
	Status   string    `json:"status"`   // "running", "completed", "error"
	Progress int       `json:"progress"` // 0-100
	Message  string    `json:"message"`  // текущее сообщение
	Error    string    `json:"error"`    // ошибка, если есть
	Started  time.Time `json:"started"`  // время начала
}

var revisionProgress = &RevisionProgress{
	Status:   "idle",
	Progress: 0,
	Message:  "Ожидание начала ревизии",
}

// Функции для обновления прогресса
func SetRevisionProgress(progress int, message string) {
	revisionProgress.mu.Lock()
	defer revisionProgress.mu.Unlock()
	revisionProgress.Progress = progress
	revisionProgress.Message = message
	if revisionProgress.Status != "error" {
		revisionProgress.Status = "running"
	}
}

func SetRevisionError(err error) {
	revisionProgress.mu.Lock()
	defer revisionProgress.mu.Unlock()
	revisionProgress.Status = "error"
	revisionProgress.Error = err.Error()
}

func SetRevisionCompleted() {
	revisionProgress.mu.Lock()
	defer revisionProgress.mu.Unlock()
	revisionProgress.Status = "completed"
	revisionProgress.Progress = 100
	revisionProgress.Message = "Ревизия завершена"
}

func ResetRevisionProgress() {
	revisionProgress.mu.Lock()
	defer revisionProgress.mu.Unlock()
	revisionProgress.Status = "running"
	revisionProgress.Progress = 0
	revisionProgress.Message = "Начало ревизии"
	revisionProgress.Error = ""
	revisionProgress.Started = time.Now()
}

func GetRevisionProgress() *RevisionProgress {
	revisionProgress.mu.RLock()
	defer revisionProgress.mu.RUnlock()
	// Создаем копию для безопасности
	return &RevisionProgress{
		Status:   revisionProgress.Status,
		Progress: revisionProgress.Progress,
		Message:  revisionProgress.Message,
		Error:    revisionProgress.Error,
		Started:  revisionProgress.Started,
	}
}
