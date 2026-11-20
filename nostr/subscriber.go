// nostr/subscriber.go
package nostr

import (
	"context"
	"database/sql"
	"log"
	"math/rand"
	"sync"
	"time"
	"turanga/config"
	"turanga/i2p"

	"github.com/nbd-wtf/go-nostr"
)

// SubscriptionManager управляет подпиской на события Nostr.
type SubscriptionManager struct {
	client    *Client
	cfg       *config.Config
	db        *sql.DB
	i2pClient *i2p.Client

	wg sync.WaitGroup
}

// BookResponseData структура для данных книги в ответе Nostr
type BookResponseData struct {
	ID           int      `json:"id"`
	Title        string   `json:"title"`
	Authors      []string `json:"authors"`
	Series       string   `json:"series,omitempty"`
	SeriesNumber string   `json:"series_number,omitempty"`
	FileType     string   `json:"file_type"`
	FileHash     string   `json:"file_hash"`
	FileSize     int64    `json:"file_size"`
	I2PAddress   string   `json:"i2p_address,omitempty"`
}

// NewSubscriptionManager создает новый экземпляр SubscriptionManager.
func NewSubscriptionManager(client *Client, cfg *config.Config, db *sql.DB, i2pc *i2p.Client) *SubscriptionManager {
	return &SubscriptionManager{
		client:    client,
		cfg:       cfg,
		db:        db,
		i2pClient: i2pc,
	}
}

// Wait ожидает завершения всех воркеров подписки.
func (sm *SubscriptionManager) Wait() {
	sm.wg.Wait()
}

// Start запускает подписку на события запросов книг (kind 8698).
// Возвращает канал для остановки подписки.
func (sm *SubscriptionManager) Start(ctx context.Context) (stop chan struct{}, err error) {
	cfg := config.GetConfig()
	// Проверяем, инициализирован ли клиент Nostr
	if sm.client == nil {
		if cfg != nil && cfg.Debug {
			log.Println("[DEBUG] Nostr клиент не инициализирован, подписка на запросы книг пропущена")
		}
		return nil, nil // Не ошибка, просто ничего не делаем
	}

	// Проверяем, включен ли клиент Nostr
	if !sm.client.IsEnabled() {
		if cfg != nil && cfg.Debug {
			log.Println("[DEBUG] Nostr клиент отключен, подписка на запросы книг пропущена")
		}
		return nil, nil // Не ошибка, просто ничего не делаем
	}

	if cfg != nil && cfg.Debug {
		log.Println("[DEBUG] Запуск подписки на запросы книг через nostr (kind: 8698)...")
	}

	// Используем только релеи, заданные в конфигурации.
	relays := sm.cfg.GetNostrRelays()

	if cfg != nil && cfg.Debug {
		log.Printf("[DEBUG] Подписка на релеях: %v", relays)
	}

	// Создаем фильтр для подписки
	sinceTime := time.Now().Add(-4 * time.Hour) // 4 часа назад
	sinceTimestamp := nostr.Timestamp(sinceTime.Unix())

	filter := nostr.Filter{
		Kinds: []int{8698, 8699}, // Подписываемся на оба kinds
		Since: &sinceTimestamp,
	}

	// Создаем канал для сигнала остановки
	stop = make(chan struct{})

	// Подписываемся на каждый релей в отдельной горутине
	for _, relayURL := range relays {
		url := relayURL
		sm.client.SetRelayStatus(url, "connecting", "Подключение к релею...")
		sm.wg.Add(1)
		go func() {
			defer sm.wg.Done()

			// Параметры повторных попыток
			retryDelay := 1 * time.Second
			maxRetryDelay := 30 * time.Second

			// Основной цикл подключения с повторными попытками
			for {
				// Проверяем, не завершен ли контекст
				select {
				case <-ctx.Done():
					if cfg != nil && cfg.Debug {
						log.Printf("[DEBUG] Контекст завершен, останавливаем попытки подключения к релею %s", url)
					}
					sm.client.SetRelayStatus(url, "stopped", "Подписка остановлена")
					return
				case <-stop:
					if cfg != nil && cfg.Debug {
						log.Printf("[DEBUG] Получен сигнал остановки, прекращаем попытки подключения к релею %s", url)
					}
					sm.client.SetRelayStatus(url, "stopped", "Подписка остановлена")
					return
				default:
				}

				sm.client.SetRelayStatus(url, "connecting", "Подключение к релею...")

				// Подключаемся к релею с таймаутом
				connectCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
				relay, err := connectRelay(connectCtx, url)
				cancel()

				if err != nil {
					if cfg != nil && cfg.Debug {
						log.Printf("[DEBUG] Не удалось подключиться к релею %s для подписки: %v", url, err)
					}
					sm.client.SetRelayStatus(url, "reconnecting", "Нет подключения: "+err.Error())

					// Ждем перед повторной попыткой или проверяем сигналы завершения
					wait := jitterDuration(retryDelay)
					select {
					case <-ctx.Done():
						if cfg != nil && cfg.Debug {
							log.Printf("[DEBUG] Контекст завершен во время ожидания повторной попытки подключения к %s", url)
						}
						sm.client.SetRelayStatus(url, "stopped", "Подписка остановлена")
						return
					case <-stop:
						if cfg != nil && cfg.Debug {
							log.Printf("[DEBUG] Получен сигнал остановки во время ожидания повторной попытки подключения к %s", url)
						}
						sm.client.SetRelayStatus(url, "stopped", "Подписка остановлена")
						return
					case <-time.After(wait):
						// Увеличиваем задержку экспоненциально
						retryDelay *= 2
						if retryDelay > maxRetryDelay {
							retryDelay = maxRetryDelay
						}
						continue // Повторяем попытку подключения
					}
				}

				// Сбросить задержку при успешном подключении
				retryDelay = 1 * time.Second

				if cfg != nil && cfg.Debug {
					log.Printf("[DEBUG] Подключились к релею %s для подписки", url)
				}

				// Подписываемся на события
				sub, err := relay.Subscribe(ctx, []nostr.Filter{filter})
				if err != nil {
					if cfg != nil && cfg.Debug {
						log.Printf("[DEBUG] Ошибка подписки на релей %s: %v", url, err)
					}
					sm.client.SetRelayStatus(url, "reconnecting", "Ошибка подписки: "+err.Error())
					relay.Close()
					wait := jitterDuration(retryDelay)
					select {
					case <-ctx.Done():
						sm.client.SetRelayStatus(url, "stopped", "Подписка остановлена")
						return
					case <-stop:
						sm.client.SetRelayStatus(url, "stopped", "Подписка остановлена")
						return
					case <-time.After(wait):
						retryDelay *= 2
						if retryDelay > maxRetryDelay {
							retryDelay = maxRetryDelay
						}
						continue
					}
				}

				if sub == nil {
					if cfg != nil && cfg.Debug {
						log.Printf("[DEBUG] Подписка вернула nil для релея %s", url)
					}
					sm.client.SetRelayStatus(url, "reconnecting", "Подписка не создана, повторное подключение")
					relay.Close()
					wait := jitterDuration(retryDelay)
					select {
					case <-ctx.Done():
						sm.client.SetRelayStatus(url, "stopped", "Подписка остановлена")
						return
					case <-stop:
						sm.client.SetRelayStatus(url, "stopped", "Подписка остановлена")
						return
					case <-time.After(wait):
						retryDelay *= 2
						if retryDelay > maxRetryDelay {
							retryDelay = maxRetryDelay
						}
						continue
					}
				}

				if cfg != nil && cfg.Debug {
					log.Printf("[DEBUG] Подписка (kind 8698/8699) на %s", url)
				}
				sm.client.SetRelayStatus(url, "connected", "Подключено, подписка активна")

				// Цикл получения событий
			mainLoop:
				for {
					select {
					case event, ok := <-sub.Events:
						if !ok {
							// Канал закрыт, переподключаемся
							if cfg != nil && cfg.Debug {
								log.Printf("[DEBUG] Канал событий закрыт для релея %s, переподключаемся", url)
							}
							sm.client.SetRelayStatus(url, "reconnecting", "Соединение потеряно, переподключение...")
							sub.Unsub()
							relay.Close()
							break mainLoop // Выходим из цикла событий и переподключаемся
						}
						// Получено новое событие
						if event != nil {
							sm.client.NoteRelayEvent(url, event.Kind)
							if cfg != nil && cfg.Debug {
								log.Printf("[DEBUG] kind %d на %s от %s", event.Kind, url, event.PubKey)
							}
							// Обрабатываем событие
							sm.handleIncomingEvent(event)
						}
					case <-stop:
						// Получен сигнал остановки
						if cfg != nil && cfg.Debug {
							log.Printf("[DEBUG] Получен сигнал остановки подписки на релей %s", url)
						}
						sm.client.SetRelayStatus(url, "stopped", "Подписка остановлена")
						sub.Unsub()
						relay.Close()
						return
					case <-ctx.Done():
						// Контекст завершен (например, приложение останавливается)
						if cfg != nil && cfg.Debug {
							log.Printf("[DEBUG] Контекст завершен, останавливаем подписку на релей %s", url)
						}
						sm.client.SetRelayStatus(url, "stopped", "Подписка остановлена")
						sub.Unsub()
						relay.Close()
						return
					}
				}
				if cfg != nil && cfg.Debug {
					log.Printf("[DEBUG] Подписка на релей %s временно завершена, переподключаемся", url)
				}
			}
		}()
	}

	if cfg != nil && cfg.Debug {
		log.Println("[DEBUG] Подписка на запросы книг через Nostr запущена")
	}
	return stop, nil
}

func jitterDuration(d time.Duration) time.Duration {
	if d <= 0 {
		return d
	}
	// Добавляем jitter до 25%, чтобы избежать синхронных переподключений.
	j := time.Duration(rand.Int63n(int64(d/4 + 1)))
	return d + j
}

// getRequestCountForUser возвращает количество запросов от пользователя за указанный период
func (sm *SubscriptionManager) getRequestCountForUser(pubkey string, duration time.Duration) (int, error) {
	sinceTime := time.Now().Add(-duration).Unix()

	var count int
	err := sm.db.QueryRow(`
        SELECT COUNT(*) 
        FROM nostr_book_requests 
        WHERE pubkey = ? AND created_at >= ?
    `, pubkey, sinceTime).Scan(&count)

	if err != nil {
		return 0, err
	}

	return count, nil
}

// IncrementFriendDownloadCount увеличивает счетчик скачанных книг от друга
func (sm *SubscriptionManager) IncrementFriendDownloadCount(pubkey string) error {
	cfg := config.GetConfig()
	if pubkey == "" {
		return nil
	}

	now := time.Now().Unix()
	_, err := sm.db.Exec(`
		INSERT INTO friends (pubkey, download_count, last_download_at, created_at, updated_at)
		VALUES (?, 1, ?, ?, ?)
		ON CONFLICT(pubkey) DO UPDATE SET 
			download_count = download_count + 1,
			last_download_at = ?,
			updated_at = ?
	`, pubkey, now, now, now, now, now)

	if err != nil {
		log.Printf("Ошибка увеличения счетчика для друга %s: %v", pubkey, err)
		return err
	}

	if cfg != nil && cfg.Debug {
		log.Printf("[DEBUG] Увеличен счетчик скачанных книг для друга %s", pubkey)
	}
	return nil
}
