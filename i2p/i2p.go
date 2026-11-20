// i2p/i2p.go
package i2p

import (
	"context"
	"errors"
	"fmt"
	"log"
	"net"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"turanga/config" // Импортируем config
	"turanga/logx"

	i2pkeys "github.com/go-i2p/i2pkeys"
	sam3_pkg "github.com/go-i2p/sam3"
)

// Состояния I2P-туннеля для отображения в UI/статусе.
const (
	TunnelStateIdle     = "idle"
	TunnelStateBuilding = "building"
	TunnelStateReady    = "ready"
	TunnelStateError    = "error"
)

// Client инкапсулирует настройки и SAM-клиент для управления туннелем.
// TunnelMetrics содержит диагностические метрики I2P-туннеля.
type TunnelMetrics struct {
	State              string `json:"state"`
	Address            string `json:"address,omitempty"`
	LastError          string `json:"last_error,omitempty"`
	StartAttempts      int64  `json:"start_attempts"`
	SuccessfulStarts   int64  `json:"successful_starts"`
	Restarts           int64  `json:"restarts"`
	Failures           int64  `json:"failures"`
	LastStartAttemptAt int64  `json:"last_start_attempt_at,omitempty"`
	LastReadyAt        int64  `json:"last_ready_at,omitempty"`
	LastFailureAt      int64  `json:"last_failure_at,omitempty"`
	LastStopAt         int64  `json:"last_stop_at,omitempty"`
}

// samStreamSession — минимальный интерфейс SAM StreamSession, необходимый
// для управления серверным туннелем. Позволяет подменять реальный SAM
// заглушками в тестах, не меняя production-поведение.
type samStreamSession interface {
	Listen() (net.Listener, error)
	Close() error
}

// samAPI — операции SAM, используемые Client при создании туннеля.
type samAPI interface {
	NewKeys(sigType ...string) (i2pkeys.I2PKeys, error)
	NewStreamSession(id string, keys i2pkeys.I2PKeys, options []string) (samStreamSession, error)
	Close() error
}

// samConnector создаёт SAM-клиент по адресу Bridge API.
type samConnector func(addr string) (samAPI, error)

// Адаптеры над sam3: приводим конкретные типы библиотеки к внутренним интерфейсам.
type sam3Client struct {
	sam *sam3_pkg.SAM
}

func (c *sam3Client) NewKeys(sigType ...string) (i2pkeys.I2PKeys, error) {
	return c.sam.NewKeys(sigType...)
}

func (c *sam3Client) NewStreamSession(id string, keys i2pkeys.I2PKeys, options []string) (samStreamSession, error) {
	session, err := c.sam.NewStreamSession(id, keys, options)
	if err != nil {
		return nil, err
	}
	return &sam3StreamSession{session: session}, nil
}

func (c *sam3Client) Close() error {
	return c.sam.Close()
}

type sam3StreamSession struct {
	session *sam3_pkg.StreamSession
}

func (s *sam3StreamSession) Listen() (net.Listener, error) {
	return s.session.Listen()
}

func (s *sam3StreamSession) Close() error {
	return s.session.Close()
}

func defaultSAMConnector(addr string) (samAPI, error) {
	sam, err := sam3_pkg.NewSAM(addr)
	if err != nil {
		return nil, err
	}
	return &sam3Client{sam: sam}, nil
}

type Client struct {
	samAddr       string // Адрес SAM API, например, "127.0.0.1:7656"
	tunnelName    string // Имя туннеля (например, "Turanga")
	localPort     int    // Локальный порт, который обслуживает туннель (например, 8698)
	address       string // Строковое представление адреса (.b32.i2p)
	samClient     samAPI
	streamSession samStreamSession
	listener      net.Listener     // Listener для входящих соединений
	mu            sync.RWMutex     // Мьютекс для потокобезопасного доступа к address и keys
	keys          *i2pkeys.I2PKeys // Сохранённые ключи туннеля
	cfg           *config.Config   // <-- Добавляем поле для конфига
	handler       http.Handler     // HTTP-обработчик, который обслуживается через I2P

	state     string
	lastError string

	// Диагностика/метрики фонового сервиса.
	startAttempts      int64
	successfulStarts   int64
	restarts           int64
	failures           int64
	lastStartAttemptAt time.Time
	lastReadyAt        time.Time
	lastFailureAt      time.Time
	lastStopAt         time.Time

	stopping int32
	stopOnce sync.Once

	// connectSAM allows tests to substitute the SAM bridge. Nil means the
	// real sam3 connector is used.
	connectSAM samConnector
}

// ErrI2PNotAvailable ошибка, если SAM API недоступно.
type ErrI2PNotAvailable struct {
	cause error
}

func (e *ErrI2PNotAvailable) Error() string {
	return fmt.Sprintf("I2P SAM API недоступно: %v", e.cause)
}

// Unwrap возвращает внутреннюю ошибку.
func (e *ErrI2PNotAvailable) Unwrap() error {
	return e.cause
}

// ErrTunnelNotReady ошибка, если туннель не готов.
type ErrTunnelNotReady struct {
	msg string
}

func (e *ErrTunnelNotReady) Error() string {
	return fmt.Sprintf("I2P туннель не готов: %v", e.msg)
}

// NewClient создает новый экземпляр клиента для взаимодействия с SAM API.
// samAddr - адрес SAM API, например, "127.0.0.1:7656".
// tunnelName - имя, которое будет использовано для туннеля.
// localPort - локальный порт, который будет прослушиваться (для серверного туннеля).
// cfg - указатель на конфигурацию, содержащую I2P-ключи.
func NewClient(samAddr, baseTunnelName string, localPort int, cfg *config.Config) *Client {
	// Генерируем уникальную часть имени туннеля
	uniqueSuffix := fmt.Sprintf("%d", time.Now().Unix()%1000) // Последние 3 цифры unix-секунды

	finalTunnelName := fmt.Sprintf("%s_%s", baseTunnelName, uniqueSuffix)

	c := &Client{
		samAddr:    samAddr,
		tunnelName: finalTunnelName,
		localPort:  localPort,
		cfg:        cfg,
		handler:    http.DefaultServeMux,
		state:      TunnelStateIdle,
	}
	return c
}

// SetBuilding помечает туннель как строящийся/подключающийся.
func (c *Client) SetBuilding() {
	c.mu.Lock()
	c.state = TunnelStateBuilding
	c.lastError = ""
	c.mu.Unlock()
}

// SetError помечает туннель как находящийся в состоянии ошибки.
func (c *Client) SetError(err error) {
	msg := ""
	if err != nil {
		msg = err.Error()
	}
	c.mu.Lock()
	c.state = TunnelStateError
	c.lastError = msg
	c.mu.Unlock()
}

func (c *Client) setReady() {
	c.mu.Lock()
	now := time.Now()
	if c.successfulStarts > 0 {
		c.restarts++
	}
	c.successfulStarts++
	c.state = TunnelStateReady
	c.lastError = ""
	c.lastReadyAt = now
	c.mu.Unlock()
}

// GetStatus возвращает текущее состояние туннеля, адрес (если известен) и текст ошибки.
func (c *Client) GetStatus() (state, address, errMsg string) {
	m := c.GetMetrics()
	return m.State, m.Address, m.LastError
}

// GetMetrics возвращает диагностические метрики I2P-туннеля.
func (c *Client) GetMetrics() TunnelMetrics {
	c.mu.RLock()
	defer c.mu.RUnlock()

	state := c.state
	if state == "" {
		state = TunnelStateIdle
	}
	errMsg := c.lastError

	// Если адрес и сессия готовы, считаем туннель готовым, даже если состояние не обновлено.
	if state != TunnelStateReady && c.keys != nil && c.address != "" && c.streamSession != nil && c.samClient != nil {
		state = TunnelStateReady
		errMsg = ""
	}

	toUnix := func(t time.Time) int64 {
		if t.IsZero() {
			return 0
		}
		return t.Unix()
	}

	return TunnelMetrics{
		State:              state,
		Address:            c.address,
		LastError:          errMsg,
		StartAttempts:      c.startAttempts,
		SuccessfulStarts:   c.successfulStarts,
		Restarts:           c.restarts,
		Failures:           c.failures,
		LastStartAttemptAt: toUnix(c.lastStartAttemptAt),
		LastReadyAt:        toUnix(c.lastReadyAt),
		LastFailureAt:      toUnix(c.lastFailureAt),
		LastStopAt:         toUnix(c.lastStopAt),
	}
}

// SetHandler задаёт HTTP-обработчик, который будет обслуживаться через I2P.
// Если handler равен nil, используется http.DefaultServeMux.
func (c *Client) SetHandler(handler http.Handler) {
	if handler == nil {
		handler = http.DefaultServeMux
	}
	c.handler = handler
}

// StartTunnel создает и запускает серверный туннель через SAM API.
// Блокирует выполнение до остановки туннеля (через StopTunnel/отмену контекста)
// или до возникновения ошибки. При неожиданной ошибке возвращает её; при
// штатной остановке возвращает nil.
func (c *Client) StartTunnel(ctx context.Context) error {
	logx.DebugfWith(c.cfg != nil && c.cfg.Debug, "I2P: Попытка создания серверного туннеля '%s' для локального порта %d через SAM (библиотека)", c.tunnelName, c.localPort)

	// Сбрасываем флаг остановки для нового цикла запуска.
	atomic.StoreInt32(&c.stopping, 0)
	c.mu.Lock()
	c.stopOnce = sync.Once{}
	c.startAttempts++
	c.lastStartAttemptAt = time.Now()
	c.state = TunnelStateBuilding
	c.lastError = ""
	c.mu.Unlock()

	// Проверим контекст на предмет отмены перед началом
	select {
	case <-ctx.Done():
		err := ctx.Err()
		c.SetError(err)
		return err
	default:
	}

	// Подключаемся к SAM через библиотеку (в тестах — через подставной коннектор).
	connect := c.connectSAM
	if connect == nil {
		connect = defaultSAMConnector
	}
	samClient, err := connect(c.samAddr)
	if err != nil {
		err = &ErrI2PNotAvailable{cause: fmt.Errorf("ошибка подключения к SAM API на %s через библиотеку: %w", c.samAddr, err)}
		c.SetError(err)
		return err
	}
	c.mu.Lock()
	c.samClient = samClient
	c.mu.Unlock()

	var keys i2pkeys.I2PKeys
	loadedKeysSuccessfully := false

	// Проверяем, есть ли сохранённые ключи в конфиге
	storedKeysText := c.cfg.GetI2PKeys()
	if storedKeysText != "" {
		logx.DebugfWith(c.cfg != nil && c.cfg.Debug, "I2P: Загружаю сохранённые ключи для туннеля '%s' из конфига", c.tunnelName)
		reader := strings.NewReader(storedKeysText)
		loadedKeys, err := i2pkeys.LoadKeysIncompat(reader)
		if err != nil {
			log.Printf("I2P: Ошибка загрузки ключей из конфига: %v. Будут сгенерированы новые.", err)
		} else {
			keys = loadedKeys
			log.Printf("I2P: Ключи для туннеля '%s' загружены из конфига.", c.tunnelName)
			loadedKeysSuccessfully = true
		}
	}

	if !loadedKeysSuccessfully {
		// Если ключи не были загружены, генерируем новые
		logx.DebugfWith(c.cfg != nil && c.cfg.Debug, "I2P: Генерирую новые ключи для туннеля '%s'", c.tunnelName)
		keys, err = samClient.NewKeys()
		if err != nil {
			err = &ErrI2PNotAvailable{cause: fmt.Errorf("ошибка генерации новых ключей через SAM: %w", err)}
			c.cleanupResources()
			c.SetError(err)
			return err
		}

		// Сохраняем новые ключи в конфиг
		writer := &strings.Builder{}
		if err := i2pkeys.StoreKeysIncompat(keys, writer); err != nil {
			log.Printf("I2P: Предупреждение: не удалось сериализовать сгенерированные ключи для сохранения: %v", err)
		} else {
			newKeysText := writer.String()
			c.cfg.SetI2PKeys(newKeysText)
			configPath := config.SavePath()
			if err := c.cfg.SaveConfig(configPath); err != nil {
				log.Printf("I2P: Предупреждение: не удалось сохранить конфигурацию с новыми ключами: %v", err)
			} else {
				log.Printf("I2P: Новые ключи для туннеля '%s' сохранены в конфиг %s.", c.tunnelName, configPath)
			}
		}
	}

	// Создаем StreamSession с использованием загруженных или сгенерированных ключей
	session, err := samClient.NewStreamSession(c.tunnelName, keys, []string{})
	if err != nil {
		err = &ErrI2PNotAvailable{cause: fmt.Errorf("ошибка создания SAM Stream Session: %w", err)}
		c.cleanupResources()
		c.SetError(err)
		return err
	}
	c.mu.Lock()
	c.streamSession = session
	c.keys = &keys
	c.address = keys.Addr().Base32()
	addr := c.address
	c.mu.Unlock()

	log.Printf("I2P: Серверный туннель '%s' успешно создан. Адрес: %s", c.tunnelName, addr)

	// Создаем StreamListener из StreamSession
	listener, err := session.Listen()
	if err != nil {
		err = &ErrI2PNotAvailable{cause: fmt.Errorf("ошибка создания SAM Stream Listener: %w", err)}
		c.cleanupResources()
		c.SetError(err)
		return err
	}
	c.mu.Lock()
	c.listener = listener
	c.mu.Unlock()

	handler := c.handler
	if handler == nil {
		handler = http.DefaultServeMux
	}
	i2pHTTPServer := &http.Server{
		Handler:      handler,
		ReadTimeout:  10 * time.Second,
		WriteTimeout: 0, // Не ограничиваем скачивание больших книг
		IdleTimeout:  120 * time.Second,
	}

	// При отмене контекста инициируем остановку, чтобы разблокировать Serve.
	watchCtx, cancelWatch := context.WithCancel(ctx)
	defer cancelWatch()
	go func() {
		<-watchCtx.Done()
		c.StopTunnel()
	}()

	c.setReady()
	logx.DebugfWith(c.cfg != nil && c.cfg.Debug, "I2P: Запускаю HTTP-сервер для туннеля '%s' на %s", c.tunnelName, addr)

	serveErr := i2pHTTPServer.Serve(listener)

	// Определяем, была ли остановка штатной.
	intentional := ctx.Err() != nil || atomic.LoadInt32(&c.stopping) == 1

	// Гарантируем освобождение ресурсов.
	c.cleanupResources()

	if intentional {
		c.mu.Lock()
		c.state = TunnelStateIdle
		c.lastError = ""
		c.address = ""
		c.keys = nil
		c.lastStopAt = time.Now()
		c.mu.Unlock()
		if serveErr != nil && !errors.Is(serveErr, http.ErrServerClosed) && !isClosedConnErr(serveErr) {
			log.Printf("I2P: HTTP-сервер туннеля '%s' остановлен: %v", c.tunnelName, serveErr)
		} else {
			log.Printf("I2P: Туннель '%s' остановлен.", c.tunnelName)
		}
		return nil
	}

	if serveErr == nil {
		serveErr = fmt.Errorf("I2P HTTP-сервер завершился без ошибки")
	}
	if !errors.Is(serveErr, http.ErrServerClosed) && !isClosedConnErr(serveErr) {
		log.Printf("HTTP server over I2P for tunnel '%s' stopped with error: %v", c.tunnelName, serveErr)
	}
	c.mu.Lock()
	c.address = ""
	c.keys = nil
	c.state = TunnelStateError
	c.lastError = serveErr.Error()
	c.failures++
	c.lastFailureAt = time.Now()
	c.mu.Unlock()
	return serveErr
}

func isClosedConnErr(err error) bool {
	if err == nil {
		return false
	}
	msg := err.Error()
	return strings.Contains(msg, "use of closed network connection") || strings.Contains(msg, "Listener closed")
}

// StopTunnel останавливает и закрывает созданный серверный туннель.
// Вызов безопасен при повторном вызове и из нескольких горутин.
func (c *Client) StopTunnel() {
	atomic.StoreInt32(&c.stopping, 1)
	c.cleanupResources()
	c.mu.Lock()
	if c.state != TunnelStateError {
		c.state = TunnelStateIdle
		c.lastError = ""
	}
	c.address = ""
	c.keys = nil
	if c.lastStopAt.IsZero() {
		c.lastStopAt = time.Now()
	}
	c.mu.Unlock()
}

// cleanupResources закрывает I2P-ресурсы. Безопасно для повторного вызова.
func (c *Client) cleanupResources() {
	c.mu.Lock()
	once := &c.stopOnce
	c.mu.Unlock()

	once.Do(func() {
		c.mu.Lock()
		listener := c.listener
		session := c.streamSession
		samClient := c.samClient
		c.listener = nil
		c.streamSession = nil
		c.samClient = nil
		c.mu.Unlock()

		if listener != nil {
			if err := listener.Close(); err != nil && !isClosedConnErr(err) {
				log.Printf("I2P: Ошибка при закрытии listener'а для туннеля '%s': %v", c.tunnelName, err)
			}
		}
		if session != nil {
			if err := session.Close(); err != nil && !isClosedConnErr(err) {
				log.Printf("I2P: Ошибка при закрытии session'ы для туннеля '%s': %v", c.tunnelName, err)
			}
		}
		if samClient != nil {
			if err := samClient.Close(); err != nil && !isClosedConnErr(err) {
				log.Printf("I2P: Ошибка при закрытии SAM клиента для туннеля '%s': %v", c.tunnelName, err)
			}
		}
	})
}

// GetTunnelAddress возвращает I2P-адрес (Base32 .b32.i2p) *созданного* туннеля.
// Возвращает ошибку *ErrTunnelNotReady, если туннель не был успешно создан или остановлен.
func (c *Client) GetTunnelAddress() (string, error) {
	c.mu.RLock()
	addr := c.address
	c.mu.RUnlock()

	if addr == "" {
		return "", &ErrTunnelNotReady{msg: "туннель не был создан или адрес пуст"}
	}
	if !isValidI2PAddress(addr) {
		return "", &ErrTunnelNotReady{msg: fmt.Sprintf("недопустимый формат адреса: %s", addr)}
	}
	return addr, nil
}

// GetTunnelName возвращает имя туннеля.
func (c *Client) GetTunnelName() string {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.tunnelName
}

// isValidI2PAddress проверяет, является ли строка потенциальным .b32.i2p адресом.
func isValidI2PAddress(addr string) bool {
	if len(addr) <= 10 {
		return false
	}
	const suffixB32 = ".b32.i2p"
	const suffixI2P = ".i2p"

	if len(addr) >= len(suffixB32) && addr[len(addr)-len(suffixB32):] == suffixB32 {
		return true
	}
	if len(addr) >= len(suffixI2P) && addr[len(addr)-len(suffixI2P):] == suffixI2P {
		return true
	}
	return false
}

// IsAvailable проверяет, был ли туннель успешно создан и не остановлен локально.
func (c *Client) IsAvailable() bool {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.keys != nil && c.address != "" && c.streamSession != nil && c.samClient != nil
}

// GetTunnelInfo возвращает информацию о *созданном* туннеле.
func (c *Client) GetTunnelInfo() (*TunnelInfo, error) {
	addr, err := c.GetTunnelAddress()
	if err != nil {
		return nil, err
	}

	info := &TunnelInfo{
		Name:    c.tunnelName,
		Type:    "server",
		Host:    "127.0.0.1",
		Port:    c.localPort,
		Address: addr,
	}
	return info, nil
}

// TunnelInfo содержит информацию о туннеле.
type TunnelInfo struct {
	Name    string
	Type    string // "server", "client"
	Host    string
	Port    int
	Address string // I2P-адрес (Destination)
}
