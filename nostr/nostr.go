// nostr/nostr.go
package nostr

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"log"
	"sync"
	"time"
	"turanga/config"
	"turanga/scanner"

	"github.com/nbd-wtf/go-nostr"
	"github.com/nbd-wtf/go-nostr/nip19"
)

// RelayStatus описывает состояние подключения к Nostr-релею.
type RelayStatus struct {
	URL           string `json:"url"`
	Status        string `json:"status"` // configured, connecting, connected, reconnecting, stopped
	Message       string `json:"message,omitempty"`
	UpdatedAt     int64  `json:"updated_at,omitempty"`
	Connects      int64  `json:"connects,omitempty"`
	Reconnects    int64  `json:"reconnects,omitempty"`
	Errors        int64  `json:"errors,omitempty"`
	LastErrorAt   int64  `json:"last_error_at,omitempty"`
	LastEventAt   int64  `json:"last_event_at,omitempty"`
	LastEventKind int    `json:"last_event_kind,omitempty"`
}

// CleanupMetrics содержит метрики периодической очистки Nostr-данных.
type CleanupMetrics struct {
	LastRunAt                int64  `json:"last_run_at,omitempty"`
	LastSuccessAt            int64  `json:"last_success_at,omitempty"`
	LastErrorAt              int64  `json:"last_error_at,omitempty"`
	LastError                string `json:"last_error,omitempty"`
	LastDeletedIncoming      int64  `json:"last_deleted_incoming_requests,omitempty"`
	LastDeletedOldOwn        int64  `json:"last_deleted_old_own_requests,omitempty"`
	LastDeletedRequestBooks  int64  `json:"last_deleted_request_books,omitempty"`
	LastDeletedResponseBooks int64  `json:"last_deleted_response_books,omitempty"`
	LastDeletedReceivedResp  int64  `json:"last_deleted_received_responses,omitempty"`
	TotalRuns                int64  `json:"total_runs,omitempty"`
	TotalErrors              int64  `json:"total_errors,omitempty"`
}

// Client обертка для работы с Nostr.
type Client struct {
	privateKey string
	publicKey  string
	enabled    bool // Будет true, если клиент может публиковать (есть ключ)
	cfg        *config.Config
	blacklist  *Blacklist
	db         *sql.DB

	relayMu       sync.RWMutex
	relayStatuses map[string]RelayStatus

	cleanupMu sync.RWMutex
	cleanup   CleanupMetrics
}

// BookRequestEventContent структура для содержимого события запроса книги
type BookRequestEventContent struct {
	Author   string `json:"author,omitempty"`
	Series   string `json:"series,omitempty"`
	Title    string `json:"title,omitempty"`
	FileHash string `json:"file_hash,omitempty"`
	Source   string `json:"source"`
	ISBN     string `json:"isbn,omitempty"`
}

// Mетоды для доступа к чёрному списку:
func (c *Client) GetBlacklist() *Blacklist {
	if c == nil {
		return nil
	}
	return c.blacklist
}

// GetPublicKey возвращает публичный ключ клиента в формате hex.
func (c *Client) GetPublicKey() string {
	if c == nil {
		return ""
	}
	return c.publicKey
}

// GetPublicKeyNpub возвращает публичный ключ клиента в формате npub.
func (c *Client) GetPublicKeyNpub() string {
	if c == nil || c.publicKey == "" {
		return ""
	}
	npub, err := nip19.EncodePublicKey(c.publicKey)
	if err != nil {
		log.Printf("Ошибка кодирования публичного ключа в npub: %v", err)
		return c.publicKey // Возвращаем hex-версию в случае ошибки
	}
	return npub
}

// IsEnabled проверяет, активен ли клиент для публикации.
func (c *Client) IsEnabled() bool {
	return c != nil && c.enabled && c.privateKey != ""
}

// NewClient создает новый экземпляр Nostr клиента.
func NewClient(cfg *config.Config, db *sql.DB) (*Client, error) {
	if cfg != nil && cfg.Debug {
		log.Println("[DEBUG] Nostr клиент инициализируется...")
	}

	// Если ключ уже есть в конфиге
	if cfg.NostrPrivateKey != "" {
		// Парсим приватный ключ (nsec)
		prefix, sk, err := nip19.Decode(cfg.NostrPrivateKey)
		if err != nil {
			return nil, fmt.Errorf("ошибка декодирования nostr_private_key из конфига: %w", err)
		}

		// Проверяем, что префикс правильный для приватного ключа
		if prefix != "nsec" {
			return nil, fmt.Errorf("nostr_private_key в конфиге должен быть в формате nsec, got prefix %s", prefix)
		}

		// Приводим sk к строке (это и есть приватный ключ в hex формате)
		privKey, ok := sk.(string)
		if !ok {
			return nil, fmt.Errorf("неожиданный тип приватного ключа после декодирования: %T", sk)
		}

		// Получаем публичный ключ
		pubKey, err := nostr.GetPublicKey(privKey)
		if err != nil {
			return nil, fmt.Errorf("ошибка получения публичного ключа: %w", err)
		}

		// Кодируем публичный ключ в формат npub для логирования
		npub, err := nip19.EncodePublicKey(pubKey)
		if err != nil {
			log.Printf("Предупреждение: Не удалось закодировать публичный ключ в npub: %v", err)
			npub = pubKey // Используем hex-версию в случае ошибки
		}
		log.Printf("Nostr клиент инициализирован. PublicKey (npub): %s", npub)

		// Создаем и инициализируем чёрный список
		blacklist := NewBlacklist()

		// Загружаем чёрный список из файла
		blacklistFile := "blacklist.txt"
		if cfg.BlacklistFile != "" {
			blacklistFile = cfg.BlacklistFile
		}
		if err := blacklist.LoadFromFile(blacklistFile); err != nil {
			log.Printf("Предупреждение: ошибка загрузки чёрного списка: %v", err)
		}

		return &Client{
			privateKey: privKey,
			publicKey:  pubKey,
			enabled:    true,
			cfg:        cfg,
			blacklist:  blacklist,
			db:         db,
		}, nil
	}

	// Если ключа нет, генерируем новый
	if cfg.Debug {
		log.Println("[DEBUG] Приватный ключ Nostr не найден в конфигурации. Генерируем новый...")
	}
	newPrivateKey := nostr.GeneratePrivateKey()

	newPublicKey, err := nostr.GetPublicKey(newPrivateKey)
	if err != nil {
		return nil, fmt.Errorf("ошибка получения публичного ключа для нового приватного: %w", err)
	}

	// Кодируем ключ в формат nsec для сохранения
	nsec, err := nip19.EncodePrivateKey(newPrivateKey)
	if err != nil {
		return nil, fmt.Errorf("ошибка кодирования нового приватного ключа в nsec: %w", err)
	}

	// Сохраняем новый ключ в конфиг
	cfg.NostrPrivateKey = nsec
	err = cfg.SaveConfig(config.SavePath())
	if err != nil {
		// Кодируем публичный ключ для логирования перед возвратом ошибки
		npub, npubErr := nip19.EncodePublicKey(newPublicKey)
		if npubErr != nil {
			log.Printf("Предупреждение: Не удалось закодировать публичный ключ в npub: %v", npubErr)
			npub = newPublicKey // Используем hex-версию
		}
		log.Printf("Предупреждение: Не удалось автоматически сохранить новый Nostr приватный ключ в конфиг. Пожалуйста, добавьте его вручную")
		log.Printf("Ваш новый публичный ключ (npub): %s", npub)
		// Возвращаем клиент без сохранения ключа в конфиг, но с новым ключом в памяти
		// Это позволит использовать Nostr в текущей сессии, но ключ будет потерян при перезапуске,
		// если не будет сохранен вручную.

		// Создаем и инициализируем чёрный список
		blacklist := NewBlacklist()
		blacklistFile := "blacklist.txt"
		if cfg.BlacklistFile != "" {
			blacklistFile = cfg.BlacklistFile
		}
		if err := blacklist.LoadFromFile(blacklistFile); err != nil {
			log.Printf("Предупреждение: ошибка загрузки чёрного списка: %v", err)
		}

		return &Client{
			privateKey: newPrivateKey,
			publicKey:  newPublicKey,
			enabled:    true, // Клиент включен, так как ключ есть в памяти
			cfg:        cfg,
			blacklist:  blacklist,
			db:         db,
		}, nil
	}

	// Кодируем публичный ключ для логирования
	npub, err := nip19.EncodePublicKey(newPublicKey)
	if err != nil {
		log.Printf("Предупреждение: Не удалось закодировать публичный ключ в npub: %v", err)
		npub = newPublicKey // Используем hex-версию
	}

	log.Printf("Новый приватный ключ Nostr успешно сгенерирован и сохранен в конфигурации.")
	log.Printf("Ваш новый публичный ключ (npub): %s", npub)

	// Создаем и инициализируем чёрный список
	blacklist := NewBlacklist()

	// Загружаем чёрный список из файла
	blacklistFile := "blacklist.txt"
	if cfg.BlacklistFile != "" {
		blacklistFile = cfg.BlacklistFile
	}
	if err := blacklist.LoadFromFile(blacklistFile); err != nil {
		log.Printf("Предупреждение: ошибка загрузки чёрного списка: %v", err)
	}

	return &Client{
		privateKey: newPrivateKey,
		publicKey:  newPublicKey,
		enabled:    true,
		cfg:        cfg,
		blacklist:  blacklist,
		db:         db,
	}, nil
}

// SetLastCleanup сохраняет время последней очистки устаревших Nostr-событий.
func (c *Client) SetLastCleanup(t time.Time) {
	if c == nil {
		return
	}
	c.cleanupMu.Lock()
	c.cleanup.LastRunAt = t.Unix()
	c.cleanup.LastSuccessAt = t.Unix()
	c.cleanup.LastError = ""
	c.cleanupMu.Unlock()
}

// SetCleanupResult сохраняет результат последней очистки Nostr-событий.
func (c *Client) SetCleanupResult(t time.Time, deletedIncoming, deletedOldOwn, deletedRequestBooks, deletedResponseBooks, deletedReceivedResponses int64, err error) {
	if c == nil {
		return
	}
	c.cleanupMu.Lock()
	c.cleanup.TotalRuns++
	c.cleanup.LastRunAt = t.Unix()
	if err != nil {
		c.cleanup.TotalErrors++
		c.cleanup.LastErrorAt = t.Unix()
		c.cleanup.LastError = err.Error()
	} else {
		c.cleanup.LastSuccessAt = t.Unix()
		c.cleanup.LastError = ""
		c.cleanup.LastDeletedIncoming = deletedIncoming
		c.cleanup.LastDeletedOldOwn = deletedOldOwn
		c.cleanup.LastDeletedRequestBooks = deletedRequestBooks
		c.cleanup.LastDeletedResponseBooks = deletedResponseBooks
		c.cleanup.LastDeletedReceivedResp = deletedReceivedResponses
	}
	c.cleanupMu.Unlock()
}

// GetCleanupMetrics возвращает метрики периодической очистки Nostr-событий.
func (c *Client) GetCleanupMetrics() CleanupMetrics {
	if c == nil {
		return CleanupMetrics{}
	}
	c.cleanupMu.RLock()
	defer c.cleanupMu.RUnlock()
	return c.cleanup
}

// GetLastCleanup возвращает время последней успешной очистки устаревших Nostr-событий.
func (c *Client) GetLastCleanup() time.Time {
	if c == nil {
		return time.Time{}
	}
	c.cleanupMu.RLock()
	defer c.cleanupMu.RUnlock()
	if c.cleanup.LastSuccessAt == 0 {
		return time.Time{}
	}
	return time.Unix(c.cleanup.LastSuccessAt, 0)
}

// SetRelayStatus обновляет состояние конкретного Nostr-релея.
func (c *Client) SetRelayStatus(url, status, message string) {
	if c == nil || url == "" {
		return
	}

	now := time.Now().Unix()
	c.relayMu.Lock()
	defer c.relayMu.Unlock()

	if c.relayStatuses == nil {
		c.relayStatuses = make(map[string]RelayStatus)
	}
	prev := c.relayStatuses[url]
	st := RelayStatus{
		URL:           url,
		Status:        status,
		Message:       message,
		UpdatedAt:     now,
		Connects:      prev.Connects,
		Reconnects:    prev.Reconnects,
		Errors:        prev.Errors,
		LastErrorAt:   prev.LastErrorAt,
		LastEventAt:   prev.LastEventAt,
		LastEventKind: prev.LastEventKind,
	}
	if status == "connected" {
		st.Connects++
	}
	if status == "reconnecting" {
		st.Reconnects++
	}
	if status == "reconnecting" || status == "error" {
		st.Errors++
		st.LastErrorAt = now
	}
	c.relayStatuses[url] = st
}

// NoteRelayEvent обновляет метрики последнего полученного события от релея.
func (c *Client) NoteRelayEvent(url string, kind int) {
	if c == nil || url == "" {
		return
	}
	now := time.Now().Unix()
	c.relayMu.Lock()
	defer c.relayMu.Unlock()
	if c.relayStatuses == nil {
		c.relayStatuses = make(map[string]RelayStatus)
	}
	st := c.relayStatuses[url]
	st.URL = url
	if st.Status == "" {
		st.Status = "connected"
	}
	st.LastEventAt = now
	st.LastEventKind = kind
	st.UpdatedAt = now
	c.relayStatuses[url] = st
}

// GetRelayStatuses возвращает снимок состояний всех известных Nostr-релеев.
func (c *Client) GetRelayStatuses() []RelayStatus {
	if c == nil {
		return nil
	}
	c.relayMu.RLock()
	defer c.relayMu.RUnlock()
	if len(c.relayStatuses) == 0 {
		return nil
	}
	statuses := make([]RelayStatus, 0, len(c.relayStatuses))
	for _, st := range c.relayStatuses {
		statuses = append(statuses, st)
	}
	return statuses
}

// PublishBookRequestEvent публикует событие запроса книги (kind 8698)
func (c *Client) PublishBookRequestEvent(ctx context.Context, author, series, title, fileHash, isbn string) error {
	cfg := config.GetConfig()
	if !c.IsEnabled() {
		if cfg != nil && cfg.Debug {
			log.Println("[DEBUG] Nostr клиент не включен, публикация запроса книги пропущена")
		}
		return nil // Не ошибка, просто не публикуем
	}

	// Валидация запроса перед публикацией
	// Проверяем, что хотя бы одно поле заполнено
	if author == "" && series == "" && title == "" && fileHash == "" && isbn == "" {
		if cfg != nil && cfg.Debug {
			log.Println("[DEBUG] Игнорируем публикацию запроса: все поля пустые")
		}
		return nil // Не ошибка, просто не публикуем
	}

	// Проверяем формат хеша (если задан)
	if fileHash != "" {
		// Хеш должен быть длиной 16 символов и содержать только [a-f0-9]
		if len(fileHash) != 16 {
			if cfg != nil && cfg.Debug {
				log.Printf("[DEBUG] Игнорируем публикацию запроса: неверная длина хеша %d", len(fileHash))
			}
			return nil // Не ошибка, просто не публикуем
		}

		// Проверяем, что хеш содержит только допустимые символы
		valid := true
		for _, char := range fileHash {
			if !((char >= 'a' && char <= 'f') || (char >= '0' && char <= '9')) {
				valid = false
				break
			}
		}

		if !valid {
			if cfg != nil && cfg.Debug {
				log.Printf("[DEBUG] Игнорируем публикацию запроса: неверные символы в хеше '%s'", fileHash)
			}
			return nil // Не ошибка, просто не публикуем
		}
	}

	// Проверяем ISBN (если задан)
	if isbn != "" {
		// Валидируем ISBN с помощью новой функции в scanner
		if !scanner.IsValidISBN(isbn) {
			if cfg != nil && cfg.Debug {
				log.Printf("[DEBUG] Игнорируем публикацию запроса: неверный ISBN '%s'", isbn)
			}
			return nil // Не ошибка, просто не публикуем
		}
	}

	// Подготавливаем содержимое события
	content := BookRequestEventContent{
		Author:   author,
		Series:   series,
		Title:    title,
		FileHash: fileHash,
		Source:   "turanga",
		ISBN:     isbn, // <-- Добавляем ISBN
	}

	// Сериализуем содержимое в JSON
	contentBytes, err := json.Marshal(content)
	if err != nil {
		return fmt.Errorf("ошибка сериализации содержимого запроса книги в JSON: %w", err)
	}

	// Создаем теги
	tags := nostr.Tags{}
	// Добавляем тег "Request"
	tags = append(tags, nostr.Tag{"t", "Request"})

	// Создаем событие
	ev := nostr.Event{
		PubKey:    c.publicKey,
		CreatedAt: nostr.Timestamp(time.Now().Unix()),
		Kind:      8698, // кастомный kind для запросов
		Tags:      tags,
		Content:   string(contentBytes),
	}

	// Подписываем событие
	err = ev.Sign(c.privateKey)
	if err != nil {
		return fmt.Errorf("ошибка подписания события запроса книги: %w", err)
	}

	// Сохраняем запрос в БД перед публикацией
	if c.db != nil {
		_, err = c.db.Exec(`
            INSERT INTO nostr_book_requests (event_id, pubkey, author, series, title, file_hash, isbn, created_at, processed, sent)
            VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
        `, ev.ID, c.publicKey, author, series, title, fileHash, isbn, ev.CreatedAt, 1, 1) // processed=1, sent=1
		if err != nil {
			log.Printf("Предупреждение: ошибка сохранения запроса в БД: %v", err)
			// Не останавливаем публикацию из-за ошибки БД
		}
	}

	// Используем только релеи, заданные в конфигурации.
	relays := c.cfg.GetNostrRelays()

	// Публикуем событие во все релays
	successCount := 0
	for _, relayURL := range relays {
		// Подключаемся к релay
		relay, err := connectRelay(ctx, relayURL)
		if err != nil {
			if cfg != nil && cfg.Debug {
				log.Printf("[DEBUG] Не удалось подключиться к релay %s для публикации запроса: %v", relayURL, err)
			}
			continue
		}

		// Публикуем
		err = relay.Publish(ctx, ev)
		relay.Close() // Всегда закрываем соединение

		if err != nil {
			if cfg != nil && cfg.Debug {
				log.Printf("[DEBUG] Ошибка публикации запроса в релay %s: %v", relayURL, err)
			}
			continue
		}

		// Если err == nil, считаем, что публикация прошла успешно
		if cfg != nil && cfg.Debug {
			log.Printf("[DEBUG] Запрос книги успешно опубликован в релay %s", relayURL)
		}
		successCount++
	}

	if successCount == 0 {
		return fmt.Errorf("не удалось опубликовать запрос ни в одном релay")
	}

	log.Printf("Запрос книги опубликован успешно в %d релee(-ях)", successCount)
	return nil
}

// Mетод для перезагрузки чёрного списка:
func (c *Client) ReloadBlacklist() error {
	cfg := config.GetConfig()
	if c.blacklist == nil {
		return nil
	}

	blacklistFile := "blacklist.txt"
	if c.cfg != nil && c.cfg.BlacklistFile != "" {
		blacklistFile = c.cfg.BlacklistFile
	}

	if cfg != nil && cfg.Debug {
		log.Printf("[DEBUG] Перезагрузка чёрного списка из %s", blacklistFile)
	}
	return c.blacklist.LoadFromFile(blacklistFile)
}

// GetBlacklistFile возвращает путь к файлу чёрного списка
func (c *Client) GetBlacklistFile() string {
	if c.cfg != nil && c.cfg.BlacklistFile != "" {
		return c.cfg.BlacklistFile
	}
	return "blacklist.txt"
}
