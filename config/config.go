// config/config.go
package config

import (
	"fmt"
	"log"
	"os"
	"path/filepath"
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
// параллельные SaveConfig (пароль, прочие настройки) могли читать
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
	Debug               bool   `ini:"debug"`
	Port                int    `ini:"port"`
	BindAddr            string `ini:"bind_addr"`
	BooksDir            string `ini:"books_dir"`
	RenameBook          string `ini:"rename_book"` // "no", "autit", "hash"
	PasswordHash        string `ini:"password_hash"`
	CatalogTitle        string `ini:"catalog_title"`
	PaginationThreshold int    `ini:"pagination_threshold"`
	MaxUploadFiles      int    `ini:"max_upload_files"`
}

// DefaultConfig возвращает конфигурацию по умолчанию
func DefaultConfig() *Config {
	return &Config{
		Debug:               false,
		Port:                8698,
		BindAddr:            "127.0.0.1",
		BooksDir:            "./books",
		RenameBook:          "no",
		PasswordHash:        "",
		CatalogTitle:        "Turanga - Каталог книг",
		PaginationThreshold: 60,
		MaxUploadFiles:      DefaultMaxUploadFiles,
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
		log.Printf("Файл конфигурации %s не найден, создаю с настройками по умолчанию", configPath)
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
	cfg.MaxUploadFiles = readInt("max_upload_files", cfg.MaxUploadFiles)

	return cfg, nil
}

// Validate проверяет корректность конфигурации
func (c *Config) Validate() error {
	// Логирование состояния debug режима
	/*
		if c.Debug {
			log.Println("Включен режим отладки (debug=true)")
		} else {
			log.Println("Режим отладки выключен (debug=false)")
		}
	*/

	// Проверяем порт
	if c.Port <= 0 || c.Port > 65535 {
		return fmt.Errorf("некорректный порт: %d (должен быть от 1 до 65535)", c.Port)
	}

	// По умолчанию слушаем только локальный интерфейс.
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
	sb.WriteString(fmt.Sprintf("MaxUploadFiles: %d\n", c.GetMaxUploadFiles()))

	return sb.String()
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
	section.Key("max_upload_files").SetValue(fmt.Sprintf("%d", c.GetMaxUploadFiles()))

	// Сохраняем хэш пароля, если он есть
	if c.PasswordHash != "" {
		section.Key("password_hash").SetValue(c.PasswordHash)
	}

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
