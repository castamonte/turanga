// nostr/events.go
package nostr

import (
	"database/sql"
	"encoding/json"
	"log"
	"net/url"
	"strings"
	"time"
	"turanga/config"
	"turanga/scanner"
	"unicode/utf8"

	"github.com/nbd-wtf/go-nostr"
)

// handleIncomingEvent обрабатывает входящие события Nostr (и запросы, и ответы).
func (sm *SubscriptionManager) handleIncomingEvent(event *nostr.Event) {
	cfg := config.GetConfig()
	switch event.Kind {
	case 8698:
		// Это запрос книги
		sm.handleIncomingBookRequest(event) // Вызываем существующую функцию обработки запросов
	case 8699:
		// Это ответ на запрос книги
		sm.handleIncomingBookResponse(event) // Новая функция для обработки ответов
	default:
		// Неизвестный kind, игнорируем или логируем
		if cfg != nil && cfg.Debug {
			log.Printf("[DEBUG] Получено событие неизвестного kind %d от %s", event.Kind, event.PubKey)
		}
		// Можно добавить логику для других kinds, если потребуется
	}
}

// handleIncomingBookRequest обрабатывает входящее событие запроса книги.
func (sm *SubscriptionManager) handleIncomingBookRequest(event *nostr.Event) {
	cfg := config.GetConfig()
	if sm.client != nil && sm.client.IsEnabled() && event.PubKey == sm.client.GetPublicKey() {
		if cfg != nil && cfg.Debug {
			log.Printf("[DEBUG] Игнорируем собственный запрос книги (kind: %d, ID: %s)", event.Kind, event.ID)
		}
		return
	}

	if cfg != nil && cfg.Debug {
		log.Printf("[DEBUG] Получен запрос книги через nostr (kind: %d, ID: %s) от pubkey: %s", event.Kind, event.ID, event.PubKey)
	}

	// 1. Проверяем черный список
	if sm.client != nil && sm.client.GetBlacklist() != nil {
		blacklist := sm.client.GetBlacklist()
		if blacklist.IsPubkeyBlocked(event.PubKey) {
			if cfg != nil && cfg.Debug {
				log.Printf("[DEBUG] Игнорируем запрос от заблокированного pubkey: %s", event.PubKey)
			}
			return
		}
	}

	// 2. Проверяем лимит запросов от этого пользователя с учетом бонусов
	if sm.cfg != nil && sm.cfg.MaxRequestsPerDay > 0 {
		// Получаем базовый лимит запросов
		baseLimit := sm.cfg.MaxRequestsPerDay

		// Проверяем, есть ли пользователь в друзьях и сколько у него бонусов
		friendBonus := 0
		var friendExists bool
		err := sm.db.QueryRow("SELECT EXISTS(SELECT 1 FROM friends WHERE pubkey = ?), COALESCE((SELECT download_count FROM friends WHERE pubkey = ?), 0)", event.PubKey, event.PubKey).Scan(&friendExists, &friendBonus)
		if err != nil {
			log.Printf("Ошибка проверки бонусов для друга %s: %v", event.PubKey, err)
		}

		// Рассчитываем эффективный лимит (базовый + бонусы)
		effectiveLimit := baseLimit + friendBonus

		requestCount, err := sm.getRequestCountForUser(event.PubKey, 24*time.Hour)
		if err != nil {
			log.Printf("Ошибка проверки количества запросов от %s: %v", event.PubKey, err)
		} else if requestCount >= effectiveLimit {
			if cfg != nil && cfg.Debug {
				log.Printf("[DEBUG] Игнорируем запрос от %s: превышен лимит (%d >= %d, базовый: %d, бонусы: %d)",
					event.PubKey, requestCount, effectiveLimit, baseLimit, friendBonus)
			}
			return
		} else {
			if cfg != nil && cfg.Debug {
				log.Printf("[DEBUG] Лимит запросов для %s: %d/%d (базовый: %d, бонусы: %d)",
					event.PubKey, requestCount, effectiveLimit, baseLimit, friendBonus)
			}
		}
	}

	// 3. Проверяем, не обрабатывали ли мы уже это событие
	var exists bool
	var isSent bool
	err := sm.db.QueryRow("SELECT EXISTS(SELECT 1 FROM nostr_book_requests WHERE event_id = ?), COALESCE(MAX(sent), 0) FROM nostr_book_requests WHERE event_id = ?", event.ID, event.ID).Scan(&exists, &isSent)
	if err != nil {
		log.Printf("Ошибка проверки существования события %s в БД: %v", event.ID, err)
		return
	}
	if exists {
		if isSent {
			if cfg != nil && cfg.Debug {
				log.Printf("[DEBUG] Ответ на запрос %s уже отправлен, игнорируем повтор", event.ID)
			}
			return
		}

		// Запрос уже обработан, но ответ не был отправлен (например, из-за ошибки публикации).
		// При повторной доставке события пробуем отправить ответ ещё раз.
		rows, qerr := sm.db.Query(`
			SELECT nrb.book_id
			FROM nostr_request_books nrb
			JOIN nostr_book_requests nbr ON nrb.request_id = nbr.id
			WHERE nbr.event_id = ?
		`, event.ID)
		if qerr != nil {
			log.Printf("Ошибка получения книг для повторной отправки ответа на запрос %s: %v", event.ID, qerr)
			return
		}
		defer rows.Close()

		var bookIDs []int64
		for rows.Next() {
			var bookID int64
			if scanErr := rows.Scan(&bookID); scanErr == nil {
				bookIDs = append(bookIDs, bookID)
			}
		}
		if rowsErr := rows.Err(); rowsErr != nil {
			log.Printf("Ошибка чтения книг для повторной отправки ответа на запрос %s: %v", event.ID, rowsErr)
		}

		if len(bookIDs) > 0 {
			if cfg != nil && cfg.Debug {
				log.Printf("[DEBUG] Повтор запроса %s: ответ не был отправлен ранее, пробуем отправить снова (%d книг)", event.ID, len(bookIDs))
			}
			go sm.sendResponse(event.PubKey, bookIDs, event.ID)
		} else if cfg != nil && cfg.Debug {
			log.Printf("[DEBUG] Повтор запроса %s: книг для ответа нет, пропускаем", event.ID)
		}
		return
	}

	// 4. Парсим содержимое события
	var requestData BookRequestEventContent // Используем существующую структуру
	if err := json.Unmarshal([]byte(event.Content), &requestData); err != nil {
		log.Printf("Ошибка парсинга запроса nostr (ID: %s): %v", event.ID, err)
		if cfg != nil && cfg.Debug {
			log.Printf("[DEBUG] Содержимое события (raw): %s", event.Content)
		}
		return
	}

	// 5. Валидация запроса
	// Проверяем, что хотя бы одно поле заполнено
	if requestData.Author == "" && requestData.Series == "" && requestData.Title == "" && requestData.FileHash == "" && requestData.ISBN == "" {
		if cfg != nil && cfg.Debug {
			log.Printf("[DEBUG] Игнорируем запрос %s: все поля пустые", event.ID)
		}
		return
	}

	// Проверяем минимальную длину для серии и названия (если заданы)
	if requestData.Series != "" && len(requestData.Series) < 4 {
		if cfg != nil && cfg.Debug {
			log.Printf("[DEBUG] Игнорируем запрос %s: серия '%s' короче 4 символов", event.ID, requestData.Series)
		}
		return
	}

	if requestData.Title != "" && len(requestData.Title) < 4 {
		if cfg != nil && cfg.Debug {
			log.Printf("[DEBUG] Игнорируем запрос %s: название '%s' короче 4 символов", event.ID, requestData.Title)
		}
		return
	}

	// Проверяем ISBN (если задан)
	if requestData.ISBN != "" {
		// Валидируем ISBN с помощью новой функции в scanner
		if !scanner.IsValidISBN(requestData.ISBN) {
			if cfg != nil && cfg.Debug {
				log.Printf("[DEBUG] Игнорируем запрос %s: неверный ISBN '%s'", event.ID, requestData.ISBN)
			}
			return
		}
	}

	if cfg != nil && cfg.Debug {
		log.Printf("[DEBUG] Детали запроса: Автор='%s', Серия='%s', Название='%s', Хеш='%s', ISBN='%s', Источник='%s'",
			requestData.Author, requestData.Series, requestData.Title, requestData.FileHash, requestData.ISBN, requestData.Source)
	}

	// 6. Сохраняем запрос в БД
	tx, err := sm.db.Begin()
	if err != nil {
		log.Printf("Ошибка начала транзакции для сохранения запроса %s: %v", event.ID, err)
		return
	}
	defer tx.Rollback() // Откат в случае ошибки

	result, err := tx.Exec(`
        INSERT INTO nostr_book_requests (event_id, pubkey, author, series, title, file_hash, isbn, created_at, processed, sent)
        VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
    `, event.ID, event.PubKey, requestData.Author, requestData.Series, requestData.Title, requestData.FileHash, requestData.ISBN, event.CreatedAt, false, false)
	if err != nil {
		log.Printf("Ошибка сохранения запроса %s в БД: %v", event.ID, err)
		return
	}

	requestID, err := result.LastInsertId()
	if err != nil {
		log.Printf("Ошибка получения ID нового запроса %s: %v", event.ID, err)
		return
	}

	// 7. Ищем книги в локальной БД по критериям запроса
	var bookIDs []int64
	query := "SELECT DISTINCT b.id FROM books b WHERE 1=1"
	args := []interface{}{}

	if requestData.Title != "" {
		// Используем title_lower для регистронезависимого поиска
		if len(requestData.Title) < 5 {
			// Если длина меньше 5, ищем точное совпадение (целиком)
			query += " AND b.title_lower = ?"
			args = append(args, strings.ToLower(requestData.Title))
		} else {
			// Если длина 5 или больше, ищем как подстроку
			query += " AND b.title_lower LIKE ?"
			args = append(args, "%"+strings.ToLower(requestData.Title)+"%")
		}
	}
	if requestData.Series != "" {
		// Используем series_lower для регистронезависимого поиска
		if len(requestData.Series) < 5 {
			// Если длина меньше 5, ищем точное совпадение (целиком)
			query += " AND b.series_lower = ?"
			args = append(args, strings.ToLower(requestData.Series))
		} else {
			// Если длина 5 или больше, ищем как подстроку
			query += " AND b.series_lower LIKE ?"
			args = append(args, "%"+strings.ToLower(requestData.Series)+"%")
		}
	}
	if requestData.Author != "" {
		// Используем last_name_lower или full_name_lower для регистронезависимого поиска
		// Сначала пробуем last_name_lower
		query += " AND EXISTS (SELECT 1 FROM book_authors ba JOIN authors a ON ba.author_id = a.id WHERE ba.book_id = b.id AND a.last_name_lower = ?)"
		args = append(args, strings.ToLower(requestData.Author))
	}
	if requestData.FileHash != "" {
		query += " AND b.file_hash = ?"
		args = append(args, requestData.FileHash)
	}
	if requestData.ISBN != "" {
		// Убираем тире и пробелы из ISBN для поиска
		cleanedISBN := strings.ReplaceAll(strings.ReplaceAll(requestData.ISBN, "-", ""), " ", "")
		query += " AND REPLACE(REPLACE(b.isbn, '-', ''), ' ', '') LIKE ?"
		args = append(args, "%"+cleanedISBN+"%")
	}

	rows, err := tx.Query(query, args...)
	if err != nil {
		log.Printf("Ошибка поиска книг для запроса %s: %v", event.ID, err)
	} else {
		defer rows.Close()
		for rows.Next() {
			var bookID int64
			if err := rows.Scan(&bookID); err == nil {
				bookIDs = append(bookIDs, bookID)
			}
		}
		if err = rows.Err(); err != nil {
			log.Printf("Ошибка итерации по результатам поиска книг для запроса %s: %v", event.ID, err)
		}
	}

	// 8. Сохраняем связи найденных книг с запросом
	for _, bookID := range bookIDs {
		var fileHash sql.NullString
		err := tx.QueryRow("SELECT file_hash FROM books WHERE id = ?", bookID).Scan(&fileHash)
		if err != nil && err != sql.ErrNoRows {
			log.Printf("Ошибка получения file_hash для книги %d: %v", bookID, err)
		}

		_, err = tx.Exec("INSERT OR IGNORE INTO nostr_request_books (request_id, book_id, file_hash) VALUES (?, ?, ?)", requestID, bookID, fileHash)
		if err != nil {
			log.Printf("Ошибка сохранения связи книги %d с запросом %d: %v", bookID, requestID, err)
		}
	}

	// 9. Помечаем запрос как обработанный
	_, err = tx.Exec("UPDATE nostr_book_requests SET processed = TRUE WHERE id = ?", requestID)
	if err != nil {
		log.Printf("Ошибка обновления статуса запроса %d: %v", requestID, err)
	}

	// 10. Фиксируем транзакцию
	err = tx.Commit()
	if err != nil {
		log.Printf("Ошибка фиксации транзакции для запроса %s: %v", event.ID, err)
		return
	}

	log.Printf("Запрос %s успешно сохранен и обработан. Найдено книг: %d", event.ID, len(bookIDs))

	// 11. Если найдены книги, отправляем ответ
	if len(bookIDs) > 0 {
		go sm.sendResponse(event.PubKey, bookIDs, event.ID) // Отправляем в фоне
	}
}

// handleIncomingBookResponse обрабатывает входящий ОТВЕТ на запрос книги (kind 8699).
func (sm *SubscriptionManager) handleIncomingBookResponse(event *nostr.Event) {
	cfg := config.GetConfig()
	if sm.client != nil && sm.client.IsEnabled() && event.PubKey == sm.client.GetPublicKey() {
		if cfg != nil && cfg.Debug {
			log.Printf("[DEBUG] Игнорируем собственный ответ на запрос книги (kind: %d, ID: %s)", event.Kind, event.ID)
		}
		return
	}
	if cfg != nil && cfg.Debug {
		log.Printf("[DEBUG] Получен ОТВЕТ на запрос книги через Nostr (kind: %d, ID: %s) от pubkey: %s", event.Kind, event.ID, event.PubKey)
	}

	// 1. Парсим содержимое события (ожидаем JSON-массив BookResponseData)
	var responseData []BookResponseData
	if err := json.Unmarshal([]byte(event.Content), &responseData); err != nil {
		log.Printf("Ошибка парсинга ОТВЕТА Nostr (ID: %s): %v", event.ID, err)
		if cfg != nil && cfg.Debug {
			log.Printf("[DEBUG] Содержимое события (raw): %s", event.Content)
		}
		return
	}

	// 2. Извлекаем информацию о запросе из тегов события ответа (NIP-10)
	var requestEventID string

	// Извлекаем информацию из тегов
	for _, tag := range event.Tags {
		if len(tag) >= 2 {
			switch tag[0] {
			case "e":
				// Тег "e" обычно содержит ID события, на которое отвечают
				// NIP-10 рекомендует использовать маркер "reply" для ответов
				if len(tag) >= 4 && tag[3] == "reply" {
					requestEventID = tag[1]
				} else if requestEventID == "" { // fallback, если маркер не указан
					requestEventID = tag[1]
				}
			case "p":
				// Тег "p" обычно содержит публичный ключ адресата
				_ = tag[1] // Заглушка, чтобы компилятор не ругался на неиспользуемую переменную tag[1]
			}
		}
	}

	if requestEventID == "" {
		log.Printf("Предупреждение: Не удалось извлечь ID исходного запроса из тегов ответа %s", event.ID)
	}

	if cfg != nil && cfg.Debug {
		log.Printf("[DEBUG] Детали ОТВЕТА: Найдено книг: %d, Ответ на запрос: %s, Отправитель ответа: %s",
			len(responseData), requestEventID, event.PubKey)
	}

	// Проверяем черный список отправителя перед обработкой
	if sm.client != nil && sm.client.GetBlacklist() != nil {
		blacklist := sm.client.GetBlacklist()
		if blacklist.IsPubkeyBlocked(event.PubKey) {
			if cfg != nil && cfg.Debug {
				log.Printf("[DEBUG] Игнорируем ответ от заблокированного pubkey: %s", event.PubKey)
			}
			return
		}
	}

	// Проверяем, является ли это ответом на НАШ запрос (отправленный НАМИ)
	var isOurRequest bool
	if requestEventID != "" && sm.client != nil {
		ourPubkey := sm.client.GetPublicKey()
		err := sm.db.QueryRow("SELECT EXISTS(SELECT 1 FROM nostr_book_requests WHERE event_id = ? AND pubkey = ?)", requestEventID, ourPubkey).Scan(&isOurRequest)
		if err != nil {
			log.Printf("Ошибка проверки, является ли запрос %s нашим: %v", requestEventID, err)
		}
	}

	if isOurRequest {
		if cfg != nil && cfg.Debug {
			log.Printf("[DEBUG] Получен ответ на НАШ запрос %s от %s", requestEventID, event.PubKey)
		}
	} else {
		if cfg != nil && cfg.Debug {
			log.Printf("[DEBUG] Получен ответ на чужой запрос %s от %s", requestEventID, event.PubKey)
		}
	}

	// 3. Проверяем, не обрабатывали ли мы уже этот ответ (по event.ID)
	var exists bool
	var isProcessed bool
	err := sm.db.QueryRow("SELECT EXISTS(SELECT 1 FROM nostr_received_responses WHERE event_id = ?), COALESCE(MAX(processed), 0) FROM nostr_received_responses WHERE event_id = ?", event.ID, event.ID).Scan(&exists, &isProcessed)
	if err != nil {
		log.Printf("Ошибка проверки существования ответа %s в БД: %v", event.ID, err)
		return
	}
	if exists {
		if cfg != nil && cfg.Debug {
			if isProcessed {
				log.Printf("[DEBUG] Ответ %s уже обработан, пропускаем повтор", event.ID)
			} else {
				log.Printf("[DEBUG] Ответ %s уже получен ранее, пропускаем повтор", event.ID)
			}
		}
		return
	}

	// 4. Сохраняем полученный ответ в БД
	tx, err := sm.db.Begin()
	if err != nil {
		log.Printf("Ошибка начала транзакции для сохранения ответа %s: %v", event.ID, err)
		return
	}
	defer tx.Rollback() // Откат в случае ошибки

	result, err := tx.Exec(`
		INSERT INTO nostr_received_responses (event_id, responder_pubkey, request_event_id, received_at, content, processed)
		VALUES (?, ?, ?, ?, ?, ?)
	`, event.ID, event.PubKey, requestEventID, event.CreatedAt, event.Content, false)
	if err != nil {
		log.Printf("Ошибка сохранения ответа %s в БД: %v", event.ID, err)
		return
	}

	responseID, err := result.LastInsertId()
	if err != nil {
		log.Printf("Ошибка получения ID нового ответа %s: %v", event.ID, err)
		responseID = 0
	}

	// 5. Валидируем и сохраняем книги из ответа (только пригодные для скачивания)
	bookIDsFromResponse := make([]int64, 0, len(responseData))
	savedFileHashes := make(map[string]bool) // Для вычеркивания из подготовленных к ответу
	seenFileHashes := make(map[string]bool)  // Дедупликация внутри одного ответа
	var blacklist *Blacklist
	if sm.client != nil {
		blacklist = sm.client.GetBlacklist()
	}

	for i, book := range responseData {
		validBook, ok := normalizeNostrResponseBook(book)
		if !ok {
			if cfg != nil && cfg.Debug {
				log.Printf("[DEBUG] Ответ %s: пропущена книга #%d — не прошла валидацию (ожидаются валидные file_hash, file_type и I2P-адрес)", event.ID, i+1)
			}
			continue
		}

		hash := validBook.FileHash
		if blacklist != nil && blacklist.IsFileHashBlocked(hash) {
			if cfg != nil && cfg.Debug {
				log.Printf("[DEBUG] Ответ %s: пропущена книга #%d — file_hash %s в чёрном списке", event.ID, i+1, hash)
			}
			continue
		}

		if seenFileHashes[hash] {
			if cfg != nil && cfg.Debug {
				log.Printf("[DEBUG] Ответ %s: пропущен дубликат книги #%d с file_hash %s", event.ID, i+1, hash)
			}
			continue
		}
		seenFileHashes[hash] = true

		// Сериализуем исходную книгу в JSON для хранения в raw_data (raw_data сохраняем как получено)
		bookJSON, jsonErr := json.Marshal(book)
		if jsonErr != nil {
			log.Printf("Предупреждение: Ошибка сериализации книги в JSON для ответа %s: %v", event.ID, jsonErr)
			bookJSON = []byte("{}")
		}

		// Преобразуем slice авторов в строку
		authorsStr := strings.Join(validBook.Authors, ", ")

		// Вставляем данные валидированной книги в таблицу nostr_response_books
		bookResult, bookErr := tx.Exec(`
        INSERT INTO nostr_response_books
        (response_id, book_id, title, authors, series, series_number, file_type, file_hash, file_size, i2p_address, raw_data)
        VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
	    `, responseID, sql.NullInt64{}, validBook.Title, authorsStr, validBook.Series, validBook.SeriesNumber, validBook.FileType, validBook.FileHash, validBook.FileSize, validBook.I2PAddress, string(bookJSON))

		if bookErr != nil {
			log.Printf("Ошибка сохранения книги из ответа (title: %s, file_hash: %s): %v", validBook.Title, validBook.FileHash, bookErr)
			continue
		}

		bookID, bookIDErr := bookResult.LastInsertId()
		if bookIDErr != nil {
			log.Printf("Ошибка получения ID новой записи книги из ответа (response_id: %d): %v", responseID, bookIDErr)
		} else {
			bookIDsFromResponse = append(bookIDsFromResponse, bookID)
		}
		savedFileHashes[validBook.FileHash] = true
	}

	// 6. Фиксируем транзакцию
	err = tx.Commit()
	if err != nil {
		log.Printf("Ошибка фиксации транзакции для ответа %s: %v", event.ID, err)
		return
	}

	log.Printf("Ответ %s успешно сохранен в БД (ID записи: %d)", event.ID, responseID)
	if len(bookIDsFromResponse) > 0 {
		log.Printf("  Сохранено валидных книг из ответа: %d (из %d). ID записей: %v", len(bookIDsFromResponse), len(responseData), bookIDsFromResponse)
	} else {
		log.Printf("  Не сохранено ни одной валидной книги из ответа (получено: %d)", len(responseData))
	}

	// 8. Помечаем ответ как обработанный
	_, err = sm.db.Exec("UPDATE nostr_received_responses SET processed = TRUE WHERE event_id = ?", event.ID)
	if err != nil {
		log.Printf("Ошибка обновления статуса ответа %s: %v", event.ID, err)
	}

	// 9. Добавляем или обновляем информацию о друге
	if event.PubKey != "" {
		now := time.Now().Unix()
		_, err = sm.db.Exec(`
			INSERT INTO friends (pubkey, download_count, last_download_at, created_at, updated_at)
			VALUES (?, 0, 0, ?, ?)
			ON CONFLICT(pubkey) DO UPDATE SET updated_at = ?
		`, event.PubKey, now, now, now)
		if err != nil {
			log.Printf("Ошибка обновления информации о друге %s: %v", event.PubKey, err)
		} else {
			if cfg != nil && cfg.Debug {
				log.Printf("[DEBUG] Информация о друге %s обновлена", event.PubKey)
			}
		}
	}

	// 10. Вычеркиваем из подготовленных к ответу только книги, которые прошли валидацию и сохранены
	if len(savedFileHashes) > 0 && requestEventID != "" {
		sm.removeBooksFromPendingResponse(requestEventID, savedFileHashes)
	}
}

const (
	maxNostrResponseBookFileSize = 100 << 20 // 100 MiB, согласовано с лимитом скачивания
	maxNostrResponseTitleLen     = 512
	maxNostrResponseSeriesLen    = 256
	maxNostrResponseAuthorLen    = 256
	maxNostrResponseAuthors      = 20
)

func truncateNostrString(s string, maxRunes int) string {
	s = strings.TrimSpace(s)
	if s == "" || maxRunes <= 0 {
		return s
	}
	if utf8.RuneCountInString(s) <= maxRunes {
		return s
	}
	runes := []rune(s)
	return string(runes[:maxRunes])
}

func normalizeNostrResponseFileType(fileType string) (string, bool) {
	t := strings.ToLower(strings.TrimSpace(fileType))
	switch t {
	case "epub", "fb2", "pdf", "djvu", "mobi", "txt", "html", "zip":
		return t, true
	case "fb2.zip", "fb2zip":
		return "fb2.zip", true
	}
	if strings.Contains(t, "fb2.zip") || strings.Contains(t, "fb2zip") {
		return "fb2.zip", true
	}
	if strings.Contains(t, "epub") {
		return "epub", true
	}
	if strings.Contains(t, "pdf") {
		return "pdf", true
	}
	if strings.Contains(t, "djvu") {
		return "djvu", true
	}
	return "", false
}

func normalizeNostrResponseI2PAddress(addr string) (string, bool) {
	addr = strings.TrimSpace(addr)
	if addr == "" {
		return "", false
	}
	u, err := url.Parse(addr)
	if err != nil || u == nil {
		return "", false
	}
	if u.Scheme != "http" {
		return "", false
	}
	host := strings.ToLower(u.Hostname())
	if host == "" || !strings.HasSuffix(host, ".b32.i2p") {
		return "", false
	}
	if u.User != nil {
		return "", false
	}
	return addr, true
}

func normalizeNostrResponseBook(book BookResponseData) (BookResponseData, bool) {
	// file_hash обязателен и должен быть валидным xxHash64 (16 hex)
	fileHash, ok := normalizeFileHash(book.FileHash)
	if !ok {
		return BookResponseData{}, false
	}

	// file_type обязателен и должен быть поддерживаемым
	fileType, ok := normalizeNostrResponseFileType(book.FileType)
	if !ok {
		return BookResponseData{}, false
	}

	// i2p_address обязателен и должен быть пригоден для скачивания
	i2pAddress, ok := normalizeNostrResponseI2PAddress(book.I2PAddress)
	if !ok {
		return BookResponseData{}, false
	}

	// file_size: <= 0 считаем неизвестным, отрицательный или слишком большой — невалидно
	var fileSize int64
	switch {
	case book.FileSize < 0:
		return BookResponseData{}, false
	case book.FileSize == 0:
		fileSize = 0
	case book.FileSize > maxNostrResponseBookFileSize:
		return BookResponseData{}, false
	default:
		fileSize = book.FileSize
	}

	title := truncateNostrString(book.Title, maxNostrResponseTitleLen)
	if title == "" {
		title = "Без названия"
	}

	series := truncateNostrString(book.Series, maxNostrResponseSeriesLen)
	seriesNumber := truncateNostrString(book.SeriesNumber, 64)

	authors := make([]string, 0, len(book.Authors))
	for _, a := range book.Authors {
		a = truncateNostrString(a, maxNostrResponseAuthorLen)
		if a != "" {
			authors = append(authors, a)
		}
		if len(authors) >= maxNostrResponseAuthors {
			break
		}
	}

	return BookResponseData{
		// ID из ответа пира не используем как локальный идентификатор
		Title:        title,
		Authors:      authors,
		Series:       series,
		SeriesNumber: seriesNumber,
		FileType:     fileType,
		FileHash:     fileHash,
		FileSize:     fileSize,
		I2PAddress:   i2pAddress,
	}, true
}

// CleanupOldEvents удаляет устаревшие события.
// Сохраняет входящие чужие запросы/ответы не менее 24 часов (для учёта max_requests_per_day)
// и дополнительно удаляет очень старые данные, чтобы ограничить рост БД при долгой работе.
func (sm *SubscriptionManager) CleanupOldEvents() {
	cfg := config.GetConfig()
	now := time.Now()
	// Удаляем входящие чужие запросы/ответы старше 25 часов.
	cutoffIncoming := now.Add(-25 * time.Hour).Unix()
	// Долгосрочная очистка очень старых записей (не влияет на лимиты за сутки).
	cutoffRetention := now.Add(-30 * 24 * time.Hour).Unix()

	if cfg != nil && cfg.Debug {
		log.Printf("[DEBUG] Очистка устаревших событий (входящие чужие >25ч: %d, долгосрочная ретенция >30д: %d)", cutoffIncoming, cutoffRetention)
	}

	var (
		deletedIncoming      int64
		deletedOldOwn        int64
		deletedRequestBooks  int64
		deletedReceivedResp  int64
		deletedResponseBooks int64
		runErr               error
	)
	defer func() {
		if sm.client != nil {
			sm.client.SetCleanupResult(now, deletedIncoming, deletedOldOwn, deletedRequestBooks, deletedResponseBooks, deletedReceivedResp, runErr)
		}
		if runErr != nil {
			log.Printf("Очистка устаревших Nostr-событий завершилась с ошибкой: %v", runErr)
			return
		}
		if cfg != nil && cfg.Debug {
			log.Printf("[DEBUG] Очистка устаревших Nostr-событий завершена: входящие чужие запросы (>25ч)=%d, старые собственные запросы (>30д)=%d, связей запрос-книга=%d, полученные ответы=%d, книги ответов=%d",
				deletedIncoming, deletedOldOwn, deletedRequestBooks, deletedReceivedResp, deletedResponseBooks)
		}
	}()

	tx, err := sm.db.Begin()
	if err != nil {
		runErr = err
		log.Printf("Ошибка начала транзакции для очистки: %v", err)
		return
	}
	defer tx.Rollback()

	ourPubkey := ""
	if sm.client != nil {
		ourPubkey = sm.client.GetPublicKey()
	}

	execCount := func(query string, args ...any) (int64, error) {
		res, err := tx.Exec(query, args...)
		if err != nil {
			return 0, err
		}
		n, _ := res.RowsAffected()
		return n, nil
	}

	// Удаляем устаревшие входящие чужие запросы
	res, err := tx.Exec(`
        DELETE FROM nostr_book_requests
        WHERE created_at < ? AND pubkey != ?
    `, cutoffIncoming, ourPubkey)
	if err != nil {
		runErr = err
		log.Printf("Ошибка удаления устаревших входящих запросов: %v", err)
		return
	}
	deletedIncoming, _ = res.RowsAffected()

	// Удаляем устаревшие связи запросов с книгами для удаляемых входящих запросов
	if n, err := execCount(`
        DELETE FROM nostr_request_books
        WHERE request_id IN (
            SELECT id FROM nostr_book_requests
            WHERE created_at < ? AND pubkey != ?
        )
    `, cutoffIncoming, ourPubkey); err == nil {
		deletedRequestBooks += n
	} else {
		runErr = err
		log.Printf("Ошибка удаления устаревших связей запросов: %v", err)
		return
	}

	// Удаляем устаревшие ответы на чужие запросы и связанные с ними книги
	if n, err := execCount(`
        DELETE FROM nostr_response_books
        WHERE response_id IN (
            SELECT id FROM nostr_received_responses
            WHERE received_at < ?
              AND request_event_id IN (
                SELECT event_id FROM nostr_book_requests WHERE pubkey != ? AND created_at < ?
              )
        )
    `, cutoffIncoming, ourPubkey, cutoffIncoming); err == nil {
		deletedResponseBooks += n
	} else {
		runErr = err
		log.Printf("Ошибка удаления книг устаревших ответов на чужие запросы: %v", err)
		return
	}
	if n, err := execCount(`
        DELETE FROM nostr_received_responses
        WHERE received_at < ?
          AND request_event_id IN (
            SELECT event_id FROM nostr_book_requests WHERE pubkey != ? AND created_at < ?
          )
    `, cutoffIncoming, ourPubkey, cutoffIncoming); err == nil {
		deletedReceivedResp += n
	} else {
		runErr = err
		log.Printf("Ошибка удаления устаревших ответов на чужие запросы: %v", err)
		return
	}

	// Долгосрочная очистка: очень старые входящие чужие запросы (на случай пропусков).
	if n, err := execCount(`
        DELETE FROM nostr_request_books
        WHERE request_id IN (
            SELECT id FROM nostr_book_requests
            WHERE created_at < ? AND pubkey != ?
        )
    `, cutoffRetention, ourPubkey); err == nil {
		deletedRequestBooks += n
	}
	if n, err := execCount(`
        DELETE FROM nostr_book_requests
        WHERE created_at < ? AND pubkey != ?
    `, cutoffRetention, ourPubkey); err == nil {
		deletedIncoming += n
	}

	// Долгосрочная очистка: очень старые полученные ответы и связанные книги.
	if n, err := execCount(`
        DELETE FROM nostr_response_books
        WHERE response_id IN (
            SELECT id FROM nostr_received_responses
            WHERE received_at < ?
              AND (
                request_event_id NOT IN (SELECT event_id FROM nostr_book_requests)
                OR request_event_id IN (SELECT event_id FROM nostr_book_requests WHERE created_at < ?)
              )
        )
    `, cutoffRetention, cutoffRetention); err == nil {
		deletedResponseBooks += n
	}
	if n, err := execCount(`
        DELETE FROM nostr_received_responses
        WHERE received_at < ?
          AND (
            request_event_id NOT IN (SELECT event_id FROM nostr_book_requests)
            OR request_event_id IN (SELECT event_id FROM nostr_book_requests WHERE created_at < ?)
          )
    `, cutoffRetention, cutoffRetention); err == nil {
		deletedReceivedResp += n
	}

	// Долгосрочная очистка: очень старые собственные запросы и их связи.
	if n, err := execCount(`
        DELETE FROM nostr_request_books
        WHERE request_id IN (
            SELECT id FROM nostr_book_requests
            WHERE created_at < ? AND pubkey = ?
        )
    `, cutoffRetention, ourPubkey); err == nil {
		deletedRequestBooks += n
	}
	res, err = tx.Exec(`
        DELETE FROM nostr_book_requests
        WHERE created_at < ? AND pubkey = ?
    `, cutoffRetention, ourPubkey)
	if err == nil {
		deletedOldOwn, _ = res.RowsAffected()
	}

	// Очистка осиротевших записей на случай рассинхронизации.
	if n, err := execCount(`DELETE FROM nostr_request_books WHERE request_id NOT IN (SELECT id FROM nostr_book_requests)`); err == nil {
		deletedRequestBooks += n
	}
	if n, err := execCount(`DELETE FROM nostr_response_books WHERE response_id NOT IN (SELECT id FROM nostr_received_responses)`); err == nil {
		deletedResponseBooks += n
	}

	runErr = tx.Commit()
	if runErr != nil {
		log.Printf("Ошибка фиксации транзакции очистки: %v", runErr)
		return
	}
}
