// config/config.go
package config

import (
	"fmt"
	"log"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"

	"gopkg.in/ini.v1"
)

const (
	// DefaultMaxAnnotationLen максимальная длина аннотации
	DefaultMaxAnnotationLen = 2025
	// DefaultMaxUploadFiles ограничивает число файлов в одном upload-запросе.
	DefaultMaxUploadFiles = 20

	// DefaultConfigFile — имя файла конфигурации по умолчанию.
	DefaultConfigFile = "turanga.conf"
)

var (
	globalConfig *Config
	// configFilePath — путь, из которого была загружена конфигурация.
	configFilePath string
)

// saveMu сериализует чтение-изменение-запись конфигурации. Без него
// параллельные SaveConfig (I2P-ключи, Nostr-ключ, пароль) могли читать
// старую версию файла и затирать изменения друг друга.
var saveMu sync.Mutex

// SetGlobalConfig устанавливает глобальную конфигурацию
func SetGlobalConfig(cfg *Config) {
	globalConfig = cfg
}

// GetConfig возвращает глобальную конфигурацию
func GetConfig() *Config {
	return globalConfig
}

// ConfigPath возвращает путь, из которого была загружена конфигурация.
// Пустая строка означает, что LoadConfig ещё не вызывался.
func ConfigPath() string {
	return configFilePath
}

// SavePath возвращает путь для сохранения конфигурации. Если конфигурация
// ещё не загружалась, используется имя по умолчанию рядом с бинарником.
func SavePath() string {
	if configFilePath != "" {
		return configFilePath
	}
	return DefaultConfigFile
}

// Config структура для хранения конфигурации приложения
type Config struct {
	Debug                         bool   `ini:"debug"`
	Port                          int    `ini:"port"`
	BindAddr                      string `ini:"bind_addr"`
	BooksDir                      string `ini:"books_dir"`
	RenameBook                    string `ini:"rename_book"` // "no", "autit", "hash"
	PasswordHash                  string `ini:"password_hash"`
	CatalogTitle                  string `ini:"catalog_title"`
	PaginationThreshold           int    `ini:"pagination_threshold"`
	NostrPrivateKey               string `ini:"nostr_private_key"`
	NostrRelays                   string `ini:"nostr_relays"`
	BlacklistFile                 string `ini:"blacklist_file"`
	MaxRequestsPerDay             int    `ini:"max_requests_per_day"`
	MaxUploadFiles                int    `ini:"max_upload_files"`
	LocalSAMAPI                   string `ini:"local_sam_api"`
	I2PKeys                       string `json:"i2p_keys,omitempty"`
	I2PSocksProxy                 string `ini:"i2p_socks_proxy"`
	VerifyHashOnDownload          bool   `ini:"verify_hash_on_download"`
	VerifyHashBeforeNostrResponse bool   `ini:"verify_hash_before_nostr_response"`
	ShowDirectDownloadToUnauth    bool   `ini:"show_direct_download_to_unauth"`
}

// DefaultConfig возвращает конфигурацию по умолчанию
func DefaultConfig() *Config {
	return &Config{
		Debug:                         false,
		Port:                          8698,
		BindAddr:                      "127.0.0.1",
		BooksDir:                      "./books",
		RenameBook:                    "no",
		PasswordHash:                  "",
		CatalogTitle:                  "Turanga - Каталог книг",
		PaginationThreshold:           60,
		NostrPrivateKey:               "",
		NostrRelays:                   "wss://relay.damus.io,wss://relay.primal.net",
		BlacklistFile:                 "blacklist.txt",
		MaxRequestsPerDay:             10,
		MaxUploadFiles:                DefaultMaxUploadFiles,
		LocalSAMAPI:                   "127.0.0.1:7656",
		I2PKeys:                       "",
		I2PSocksProxy:                 "127.0.0.1:4447",
		VerifyHashOnDownload:          false,
		VerifyHashBeforeNostrResponse: false,
		ShowDirectDownloadToUnauth:    false,
	}
}

// LoadConfig загружает конфигурацию из файла
func LoadConfig(configPath string) (*Config, error) {
	cfg := DefaultConfig()

	if abs, err := filepath.Abs(configPath); err == nil {
		configFilePath = abs
	} else {
		configFilePath = configPath
	}

	// Проверяем существование файла конфигурации
	if _, err := os.Stat(configPath); os.IsNotExist(err) {
		if cfg.Debug {
			log.Printf("[DEBUG] Файл конфигурации %s не найден, создаю с настройками по умолчанию", configPath)
		}
		if err := cfg.Validate(); err != nil {
			return nil, fmt.Errorf("ошибка валидации конфигурации по умолчанию: %w", err)
		}
		if err := cfg.SaveConfig(configPath); err != nil {
			return nil, fmt.Errorf("не удалось создать файл конфигурации %s: %w", configPath, err)
		}
		return cfg, nil
	}

	// Загружаем INI-файл
	iniCfg, err := ini.Load(configPath)
	if err != nil {
		return nil, fmt.Errorf("ошибка загрузки файла конфигурации %s: %w", configPath, err)
	}

	// Читаем секцию по умолчанию
	defaultSection := iniCfg.Section("")

	// Функция для безопасного чтения строковых значений
	readString := func(key string, defaultValue string) string {
		if value := defaultSection.Key(key).String(); value != "" {
			return value
		}
		return defaultValue
	}

	// Функция для безопасного чтения целочисленных значений
	readInt := func(key string, defaultValue int) int {
		if value, err := defaultSection.Key(key).Int(); err == nil {
			return value
		}
		return defaultValue
	}

	// Функция для безопасного чтения булевых значений
	readBool := func(key string, defaultValue bool) bool {
		if value, err := defaultSection.Key(key).Bool(); err == nil {
			return value
		}
		return defaultValue
	}

	// Заполняем структуру конфигурации значениями из файла
	cfg.Debug = readBool("debug", cfg.Debug)
	cfg.Port = readInt("port", cfg.Port)
	cfg.BindAddr = readString("bind_addr", cfg.BindAddr)
	cfg.BooksDir = readString("books_dir", cfg.BooksDir)
	cfg.RenameBook = readString("rename_book", cfg.RenameBook)
	cfg.PasswordHash = readString("password_hash", cfg.PasswordHash)
	cfg.CatalogTitle = readString("catalog_title", cfg.CatalogTitle)
	cfg.PaginationThreshold = readInt("pagination_threshold", cfg.PaginationThreshold)
	cfg.NostrPrivateKey = readString("nostr_private_key", cfg.NostrPrivateKey)
	cfg.NostrRelays = readString("nostr_relays", cfg.NostrRelays)
	cfg.BlacklistFile = readString("blacklist_file", cfg.BlacklistFile)
	cfg.MaxRequestsPerDay = readInt("max_requests_per_day", cfg.MaxRequestsPerDay)
	cfg.MaxUploadFiles = readInt("max_upload_files", cfg.MaxUploadFiles)
	cfg.LocalSAMAPI = readString("local_sam_api", cfg.LocalSAMAPI)
	cfg.I2PKeys = readString("i2p_keys", cfg.I2PKeys)
	cfg.I2PSocksProxy = readString("i2p_socks_proxy", cfg.I2PSocksProxy)
	cfg.VerifyHashOnDownload = readBool("verify_hash_on_download", cfg.VerifyHashOnDownload)
	cfg.VerifyHashBeforeNostrResponse = readBool("verify_hash_before_nostr_response", cfg.VerifyHashBeforeNostrResponse)
	cfg.ShowDirectDownloadToUnauth = readBool("show_direct_download_to_unauth", cfg.ShowDirectDownloadToUnauth)

	return cfg, nil
}

// Validate проверяет корректность конфигурации
func (c *Config) Validate() error {
	// Проверяем порт
	if c.Port <= 0 || c.Port > 65535 {
		return fmt.Errorf("некорректный порт: %d (должен быть от 1 до 65535)", c.Port)
	}

	// По умолчанию слушаем только локальный интерфейс: внешний доступ идёт через I2P.
	c.BindAddr = strings.TrimSpace(c.BindAddr)
	if c.BindAddr == "" {
		c.BindAddr = "127.0.0.1"
	}

	// Проверяем BooksDir
	if c.BooksDir == "" {
		return fmt.Errorf("каталог с книгами (books_dir) не может быть пустым")
	}

	// Проверяем, что это допустимый путь (базовая проверка)
	if strings.ContainsAny(c.BooksDir, "\x00") {
		return fmt.Errorf("каталог с книгами (books_dir) содержит недопустимые символы")
	}

	// Валидация нового поля rename_book
	c.RenameBook = strings.ToLower(strings.TrimSpace(c.RenameBook))
	validRenameOptions := map[string]bool{"no": true, "autit": true, "hash": true}
	if !validRenameOptions[c.RenameBook] {
		// Устанавливаем значение по умолчанию, если указано недопустимое значение
		log.Printf("Недопустимое значение rename_book: '%s'. Использую 'no' по умолчанию.", c.RenameBook)
		c.RenameBook = "no"
	}

	// Проверяем CatalogTitle
	if c.CatalogTitle == "" {
		c.CatalogTitle = "Turanga - Каталог книг" // Устанавливаем значение по умолчанию
	}

	// Проверяем PaginationThreshold
	if c.PaginationThreshold <= 0 {
		log.Printf("Недопустимое значение pagination_threshold: %d. Использую 60 по умолчанию.", c.PaginationThreshold)
		c.PaginationThreshold = 60
	}

	// NostrPrivateKey валидируется при использовании, здесь просто проверим формат
	if c.NostrPrivateKey != "" && !strings.HasPrefix(c.NostrPrivateKey, "nsec") {
		// Можно добавить более строгую проверку формата nsec ключа
		log.Printf("Предупреждение: Nostr Private Key не начинается с 'nsec'. Проверьте формат.")
	}

	// Проверяем NostrRelays (может быть пустым, но если заданы, проверяем формат)
	if c.NostrRelays != "" {
		relays := strings.Split(c.NostrRelays, ",")
		for i, relay := range relays {
			relay = strings.TrimSpace(relay)
			if relay != "" && !strings.HasPrefix(relay, "wss://") && !strings.HasPrefix(relay, "ws://") {
				log.Printf("Предупреждение: Nostr Relay #%d не начинается с 'wss://' или 'ws://': %s", i+1, relay)
			}
			relays[i] = relay
		}
		// Нормализуем список релays
		c.NostrRelays = strings.Join(relays, ",")
	}

	// Проверяем LocalSAMAPI (может быть пустым, если I2P не используется)
	if c.LocalSAMAPI != "" {
		// Простейшая проверка, что это похоже на адрес в формате host:port
		// Разбиваем по ':'
		parts := strings.Split(c.LocalSAMAPI, ":")
		if len(parts) != 2 {
			log.Printf("Предупреждение: Local SAM API Address не в формате host:port: %s", c.LocalSAMAPI)
			// Можно установить значение по умолчанию или вернуть ошибку
			// Пока просто логируем предупреждение
		} else {
			hostPart := parts[0]
			portPart := parts[1]

			// Проверяем, что порт - это число
			if _, err := strconv.Atoi(portPart); err != nil {
				log.Printf("Предупреждение: Local SAM API Address содержит недопустимый номер порта: %s", c.LocalSAMAPI)
			}

			// Проверяем, что хост не пуст и не содержит пробелов
			if hostPart == "" || strings.ContainsAny(hostPart, " \t\n\r") {
				log.Printf("Предупреждение: Local SAM API Address содержит недопустимый хост: %s", c.LocalSAMAPI)
			}
		}
	} else {
		// Если не задан, используем значение по умолчанию (уже установлено в DefaultConfig)
		// Можно логировать, что SAM не используется
		if c.Debug {
			log.Println("[DEBUG] Local SAM API Address не задан, I2P SAM API не будет использоваться.")
		}
	}

	// Проверяем BlacklistFile
	if c.BlacklistFile == "" {
		c.BlacklistFile = "blacklist.txt" // Устанавливаем значение по умолчанию
	}

	// Проверяем MaxRequestsPerDay
	if c.MaxRequestsPerDay <= 0 {
		c.MaxRequestsPerDay = 10 // Значение по умолчанию
	}

	// Проверяем MaxUploadFiles
	if c.MaxUploadFiles <= 0 {
		log.Printf("Недопустимое значение max_upload_files: %d. Использую %d по умолчанию.", c.MaxUploadFiles, DefaultMaxUploadFiles)
		c.MaxUploadFiles = DefaultMaxUploadFiles
	}

	return nil
}

// String возвращает строковое представление конфигурации
func (c *Config) String() string {
	var sb strings.Builder
	sb.WriteString(fmt.Sprintf("Debug: %t\n", c.Debug))
	sb.WriteString(fmt.Sprintf("Port: %d\n", c.Port))
	sb.WriteString(fmt.Sprintf("BindAddr: %s\n", c.GetBindAddr()))
	sb.WriteString(fmt.Sprintf("BooksDir: %s\n", c.BooksDir))
	sb.WriteString(fmt.Sprintf("RenameBook: %s\n", c.RenameBook))
	if c.PasswordHash == "" {
		sb.WriteString("PasswordHash: (не задан)\n")
	} else {
		sb.WriteString("PasswordHash: (скрыт)\n")
	}
	sb.WriteString(fmt.Sprintf("CatalogTitle: %s\n", c.CatalogTitle))
	sb.WriteString(fmt.Sprintf("PaginationThreshold: %d\n", c.PaginationThreshold))
	sb.WriteString(fmt.Sprintf("NostrPrivateKey: %s\n", func() string {
		if c.NostrPrivateKey == "" {
			return "(не задан)"
		}
		// Не показываем полный ключ в логах, только префикс
		if len(c.NostrPrivateKey) > 8 {
			return c.NostrPrivateKey[:8] + "..."
		}
		return "(скрыт)"
	}()))
	sb.WriteString(fmt.Sprintf("NostrRelays: %s\n", c.NostrRelays))
	sb.WriteString(fmt.Sprintf("BlacklistFile: %s\n", c.BlacklistFile))
	sb.WriteString(fmt.Sprintf("MaxRequestsPerDay: %d\n", c.MaxRequestsPerDay))
	sb.WriteString(fmt.Sprintf("MaxUploadFiles: %d\n", c.GetMaxUploadFiles()))
	sb.WriteString(fmt.Sprintf("LocalSAMAPI: %s\n", c.LocalSAMAPI))
	sb.WriteString(fmt.Sprintf("VerifyHashOnDownload: %t\n", c.VerifyHashOnDownload))
	sb.WriteString(fmt.Sprintf("VerifyHashBeforeNostrResponse: %t\n", c.VerifyHashBeforeNostrResponse))
	sb.WriteString(fmt.Sprintf("ShowDirectDownloadToUnauth: %t\n", c.ShowDirectDownloadToUnauth))

	return sb.String()
}

// GetNostrRelays возвращает релеи из nostr_relays без пустых значений.
// Список определяется только конфигурацией: встроенных релеев нет.
func (c *Config) GetNostrRelays() []string {
	if c == nil {
		return nil
	}
	raw := strings.TrimSpace(c.NostrRelays)
	if raw == "" {
		return nil
	}
	parts := strings.Split(raw, ",")
	relays := make([]string, 0, len(parts))
	for _, part := range parts {
		part = strings.TrimSpace(part)
		if part != "" {
			relays = append(relays, part)
		}
	}
	return relays
}

// GetBindAddr возвращает адрес, на котором слушает локальный HTTP-сервер.
func (c *Config) GetBindAddr() string {
	addr := strings.TrimSpace(c.BindAddr)
	if addr == "" {
		return "127.0.0.1"
	}
	return addr
}

// GetAbsolutePath возвращает абсолютный путь для относительного пути из конфига
// rootPath - путь к корню приложения
func (c *Config) GetAbsolutePath(rootPath, relativePath string) string {
	if filepath.IsAbs(relativePath) {
		return relativePath
	}
	return filepath.Join(rootPath, relativePath)
}

// GetBooksDirAbs возвращает абсолютный путь к каталогу с книгами
func (c *Config) GetBooksDirAbs(rootPath string) string {
	return c.GetAbsolutePath(rootPath, c.BooksDir)
}

// GetRenameBook возвращает значение настройки rename_book
func (c *Config) GetRenameBook() string {
	// Уже валидировано в Validate, но на всякий случай
	validRenameOptions := map[string]bool{"no": true, "autit": true, "hash": true}
	if validRenameOptions[c.RenameBook] {
		return c.RenameBook
	}
	return "no" // Значение по умолчанию, если что-то пошло не так
}

// GetCatalogTitle возвращает название каталога
func (c *Config) GetCatalogTitle() string {
	if c.CatalogTitle == "" {
		return "Turanga - Каталог книг"
	}
	return c.CatalogTitle
}

// GetMaxAnnotationLength возвращает максимальную длину аннотации
func (c *Config) GetMaxAnnotationLength() int {
	// Всегда возвращаем захардкоженное значение
	return DefaultMaxAnnotationLen
}

// GetMaxUploadFiles возвращает максимальное число файлов в одном upload-запросе.
func (c *Config) GetMaxUploadFiles() int {
	if c.MaxUploadFiles <= 0 {
		return DefaultMaxUploadFiles
	}
	return c.MaxUploadFiles
}

// SaveConfig сохраняет конфигурацию в файл.
// Операция сериализуется: параллельные вызовы не могут прочитать старую
// версию файла и затереть изменения друг друга. Запись выполняется через
// временный файл с последующим rename, чтобы при сбое не оставить
// повреждённый файл конфигурации.
func (c *Config) SaveConfig(configPath string) error {
	saveMu.Lock()
	defer saveMu.Unlock()

	// Преобразуем путь в абсолютный, если он относительный
	absConfigPath := configPath
	if !filepath.IsAbs(configPath) {
		// Получаем путь к исполняемому файлу
		execPath, err := os.Executable()
		if err != nil {
			return fmt.Errorf("ошибка получения пути к исполняемому файлу: %w", err)
		}
		execDir := filepath.Dir(execPath)
		absConfigPath = filepath.Join(execDir, configPath)
	}

	// Загружаем существующий файл, чтобы не потерять неизвестные ключи и комментарии
	cfg := ini.Empty()
	if _, statErr := os.Stat(absConfigPath); statErr == nil {
		if loaded, loadErr := ini.Load(absConfigPath); loadErr == nil {
			cfg = loaded
		} else {
			log.Printf("Предупреждение: не удалось прочитать существующий конфиг %s: %v", absConfigPath, loadErr)
		}
	}
	section := cfg.Section("")

	// Записываем все значения
	section.Key("debug").SetValue(fmt.Sprintf("%t", c.Debug))
	section.Key("port").SetValue(fmt.Sprintf("%d", c.Port))
	section.Key("bind_addr").SetValue(c.GetBindAddr())
	section.Key("books_dir").SetValue(c.BooksDir)
	section.Key("rename_book").SetValue(c.RenameBook)
	section.Key("catalog_title").SetValue(c.CatalogTitle)
	section.Key("pagination_threshold").SetValue(fmt.Sprintf("%d", c.PaginationThreshold))
	section.Key("nostr_private_key").SetValue(c.NostrPrivateKey)
	section.Key("nostr_relays").SetValue(c.NostrRelays)
	section.Key("blacklist_file").SetValue(c.BlacklistFile)
	section.Key("max_requests_per_day").SetValue(fmt.Sprintf("%d", c.MaxRequestsPerDay))
	section.Key("max_upload_files").SetValue(fmt.Sprintf("%d", c.GetMaxUploadFiles()))
	section.Key("local_sam_api").SetValue(c.LocalSAMAPI)
	section.Key("i2p_keys").SetValue(c.I2PKeys)
	section.Key("i2p_socks_proxy").SetValue(c.I2PSocksProxy)
	section.Key("verify_hash_on_download").SetValue(fmt.Sprintf("%t", c.VerifyHashOnDownload))
	section.Key("verify_hash_before_nostr_response").SetValue(fmt.Sprintf("%t", c.VerifyHashBeforeNostrResponse))
	section.Key("show_direct_download_to_unauth").SetValue(fmt.Sprintf("%t", c.ShowDirectDownloadToUnauth))

	// Сохраняем хэш пароля (ключ присутствует всегда, в т.ч. при первичном создании конфига)
	section.Key("password_hash").SetValue(c.PasswordHash)

	// Создаем каталог, если он не существует
	configDir := filepath.Dir(absConfigPath)
	if err := os.MkdirAll(configDir, 0755); err != nil {
		return fmt.Errorf("ошибка создания каталога для конфигурации: %w", err)
	}

	// Сохраняем во временный файл в том же каталоге, затем атомарно заменяем.
	tmpFile, err := os.CreateTemp(configDir, ".turanga.conf-*")
	if err != nil {
		return fmt.Errorf("ошибка создания временного файла конфигурации: %w", err)
	}
	tmpPath := tmpFile.Name()
	if err := tmpFile.Close(); err != nil {
		os.Remove(tmpPath)
		return fmt.Errorf("ошибка закрытия временного файла конфигурации: %w", err)
	}
	defer os.Remove(tmpPath)

	// Конфиг содержит приватные ключи, поэтому не даём ему быть доступным всем.
	mode := os.FileMode(0600)
	if info, statErr := os.Stat(absConfigPath); statErr == nil {
		mode = info.Mode().Perm()
	}
	if err := os.Chmod(tmpPath, mode); err != nil {
		return fmt.Errorf("ошибка установки прав на временный файл конфигурации: %w", err)
	}

	if err := cfg.SaveTo(tmpPath); err != nil {
		return fmt.Errorf("ошибка сохранения конфигурации: %w", err)
	}
	if err := os.Rename(tmpPath, absConfigPath); err != nil {
		return fmt.Errorf("ошибка замены файла конфигурации: %w", err)
	}
	return nil
}

// GetSAMAPIAddress возвращает адрес SAM API
func (c *Config) GetSAMAPIAddress() string {
	if c.LocalSAMAPI != "" {
		return c.LocalSAMAPI
	}
	return "127.0.0.1:7656" // Значение по умолчанию
}

// Методы для работы с I2PKeys
func (c *Config) GetI2PKeys() string {
	return c.I2PKeys
}

func (c *Config) SetI2PKeys(keysText string) {
	c.I2PKeys = keysText
}
