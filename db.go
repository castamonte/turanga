// db.go
package main

import (
	"database/sql"
	"fmt"
	"io"
	"log"
	"net/url"
	"os"
	"path/filepath"
	"strings"

	"turanga/config"
	"turanga/logx"

	xxhash "github.com/cespare/xxhash/v2"
	_ "github.com/mattn/go-sqlite3"
)

var db *sql.DB

// initDB инициализирует подключение к базе данных
func initDB(rootPath string) {
	var err error
	dbPath := filepath.Join(rootPath, "turanga.db")

	// Используем = вместо := чтобы присвоить значение глобальной переменной
	db, err = sql.Open("sqlite3", sqliteDSN(dbPath))
	if err != nil {
		log.Fatalf("Ошибка открытия БД %s: %v", dbPath, err)
	}

	db.SetMaxOpenConns(10) // Установить максимальное количество соединений в пуле
	db.SetMaxIdleConns(5)  // Установить максимальное количество idle соединений
	// Установить время жизни соединения (опционально)
	db.SetConnMaxLifetime(0) // 0 означает бессрочно

	// Добавим проверку соединения, чтобы убедиться, что БД открыта
	if err = db.Ping(); err != nil {
		log.Fatalf("Ошибка подключения к БД %s: %v", dbPath, err)
	}

	log.Printf("База данных успешно открыта: %s", dbPath)

	// Применяем миграции схемы. Версия хранится в PRAGMA user_version,
	// поэтому повторный запуск не выполняет уже применённые изменения.
	if err := applyMigrations(); err != nil {
		log.Fatalf("Ошибка миграции схемы БД: %v", err)
	}

	// Убираем ссылки, оставшиеся от удалённых книг/запросов. Это безопасно:
	// затрагиваются только записи, указывающие на несуществующие строки.
	if err := cleanupOrphanedRows(); err != nil {
		log.Fatalf("Ошибка очистки осиротевших записей: %v", err)
	}

	if err := createIndexes(); err != nil {
		log.Fatalf("Ошибка создания индексов БД: %v", err)
	}

	verifyDatabaseSettings()
}

// currentSchemaVersion — версия схемы БД, которую понимает эта сборка.
const currentSchemaVersion = 2

// schemaMigration описывает одно изменение схемы.
type schemaMigration struct {
	version int
	name    string
	apply   func(*sql.Tx) error
}

// schemaMigrations должны идти по возрастанию version. Для существующих БД
// с user_version = 0 выполняются все миграции: CREATE TABLE IF NOT EXISTS
// безопасно пропустит уже созданные таблицы.
var schemaMigrations = []schemaMigration{
	{version: 1, name: "базовая схема", apply: createBaseSchema},
	{version: 2, name: "каскадное удаление book_authors", apply: migrateBookAuthorsCascade},
}

// applyMigrations доводит схему БД до currentSchemaVersion.
func applyMigrations() error {
	var version int
	if err := db.QueryRow("PRAGMA user_version").Scan(&version); err != nil {
		return fmt.Errorf("не удалось прочитать версию схемы БД: %w", err)
	}

	if version > currentSchemaVersion {
		return fmt.Errorf("версия схемы БД %d новее поддерживаемой %d; обновите приложение", version, currentSchemaVersion)
	}
	if version == currentSchemaVersion {
		return nil
	}

	logx.Debugf("БД: версия схемы %d, обновляю до %d", version, currentSchemaVersion)

	for _, migration := range schemaMigrations {
		if migration.version <= version {
			continue
		}

		logx.Debugf("БД: применяю миграцию %d (%s)", migration.version, migration.name)

		tx, err := db.Begin()
		if err != nil {
			return fmt.Errorf("миграция %d: не удалось начать транзакцию: %w", migration.version, err)
		}

		if err := migration.apply(tx); err != nil {
			tx.Rollback()
			return fmt.Errorf("миграция %d (%s): %w", migration.version, migration.name, err)
		}

		if _, err := tx.Exec(fmt.Sprintf("PRAGMA user_version = %d", migration.version)); err != nil {
			tx.Rollback()
			return fmt.Errorf("миграция %d: не удалось сохранить версию схемы: %w", migration.version, err)
		}
		if err := tx.Commit(); err != nil {
			return fmt.Errorf("миграция %d: не удалось зафиксировать транзакцию: %w", migration.version, err)
		}

		version = migration.version
	}

	return nil
}

// createBaseSchema создаёт все таблицы и триггеры базовой схемы.
func createBaseSchema(tx *sql.Tx) error {
	_, err := tx.Exec(`
        CREATE TABLE IF NOT EXISTS books (
            id INTEGER PRIMARY KEY AUTOINCREMENT,
            title TEXT,
            title_lower TEXT,
            series TEXT,
            series_lower TEXT,
            series_number TEXT,
            published_at TEXT,
            isbn TEXT,
            year TEXT,
            publisher TEXT,
            file_url TEXT,
            file_type TEXT,
            file_hash TEXT UNIQUE,
            file_size INTEGER,
            over18 INTEGER DEFAULT 0
        );
        
        CREATE TABLE IF NOT EXISTS authors (
            id INTEGER PRIMARY KEY AUTOINCREMENT,
            full_name TEXT UNIQUE,  -- Для отображения, UNIQUE для предотвращения дубликатов
            full_name_lower TEXT,    -- Для поиска
            last_name_lower TEXT   -- Для сортировки
        );
        
        CREATE TABLE IF NOT EXISTS book_authors (
            book_id INTEGER,
            author_id INTEGER,
            FOREIGN KEY(book_id) REFERENCES books(id) ON DELETE CASCADE,
            FOREIGN KEY(author_id) REFERENCES authors(id) ON DELETE CASCADE,
            UNIQUE(book_id, author_id)
        );

        CREATE TABLE IF NOT EXISTS tags (
            id INTEGER PRIMARY KEY AUTOINCREMENT,
            name TEXT UNIQUE NOT NULL CHECK(LENGTH(name) <= 24)
        );

        CREATE TABLE IF NOT EXISTS book_tags (
            book_id INTEGER,
            tag_id INTEGER,
            FOREIGN KEY(book_id) REFERENCES books(id) ON DELETE CASCADE,
            FOREIGN KEY(tag_id) REFERENCES tags(id) ON DELETE CASCADE,
            UNIQUE(book_id, tag_id)
        );

        -- Таблица для хранения входящих запросов книг через Nostr (kind 8698)
        CREATE TABLE IF NOT EXISTS nostr_book_requests (
            id INTEGER PRIMARY KEY AUTOINCREMENT,
            event_id TEXT UNIQUE NOT NULL, -- ID события Nostr (hex)
            pubkey TEXT NOT NULL,           -- Публичный ключ отправителя (hex)
            author TEXT,                    -- Автор из запроса
            series TEXT,                    -- Серия из запроса
            title TEXT,                     -- Название из запроса
            file_hash TEXT,                 -- Хеш файла из запроса
            isbn TEXT,                      -- ISDN из запроса
            created_at INTEGER NOT NULL,    -- Время создания события (UNIX timestamp)
            processed BOOLEAN NOT NULL DEFAULT FALSE, -- Флаг обработки
            sent BOOLEAN NOT NULL DEFAULT FALSE,      -- Флаг отправки ответа
            UNIQUE(event_id)                -- Гарантируем уникальность события
        );

        -- Таблица связи между запросами и найденными книгами
        CREATE TABLE IF NOT EXISTS nostr_request_books (
            request_id INTEGER NOT NULL,
            book_id INTEGER NOT NULL,
            file_hash TEXT,
            FOREIGN KEY (request_id) REFERENCES nostr_book_requests (id) ON DELETE CASCADE,
            FOREIGN KEY (book_id) REFERENCES books (id) ON DELETE CASCADE,
            UNIQUE(request_id, book_id) -- Гарантируем уникальность связи
        );

        -- Таблица для хранения ответов, полученных на наши запросы (kind 8699)
        CREATE TABLE IF NOT EXISTS nostr_received_responses (
            id INTEGER PRIMARY KEY AUTOINCREMENT,
            event_id TEXT UNIQUE NOT NULL,           -- ID события ответа Nostr (hex)
            responder_pubkey TEXT NOT NULL,          -- Публичный ключ отправителя ответа (hex)
            request_event_id TEXT NOT NULL,          -- ID события запроса, на который дан ответ
            received_at INTEGER NOT NULL,            -- Время получения события (UNIX timestamp)
            content TEXT NOT NULL,                   -- Содержимое события (JSON с массивом BookResponseData)
            processed BOOLEAN NOT NULL DEFAULT FALSE -- Флаг обработки/отображения пользователю
        );

        -- Таблица для хранения данных о книгах из полученных ответов
        CREATE TABLE IF NOT EXISTS nostr_response_books (
            id INTEGER PRIMARY KEY AUTOINCREMENT,
            response_id INTEGER NOT NULL,           -- Ссылка на ответ, в котором получена книга
            book_id INTEGER,                        -- ID книги в нашей локальной БД (если найдена)
            title TEXT NOT NULL,                    -- Название книги из ответа
            authors TEXT NOT NULL,                  -- Авторы книги из ответа (строка, разделенная запятыми)
            series TEXT,                            -- Серия из ответа
            series_number TEXT,                     -- Номер в серии из ответа
            file_type TEXT NOT NULL,                -- Тип файла из ответа
            file_hash TEXT,                         -- Хеш файла из ответа
            file_size INTEGER,                      -- Размер файла из ответа
            raw_data TEXT NOT NULL,                 -- Полные необработанные данные книги (JSON BookResponseData)
            i2p_address TEXT,                       -- Ссылка на книгу в i2p
            FOREIGN KEY (response_id) REFERENCES nostr_received_responses (id) ON DELETE CASCADE
        );

        -- Таблица для хранения друзей (источников книг)
        CREATE TABLE IF NOT EXISTS friends (
            id INTEGER PRIMARY KEY AUTOINCREMENT,
            pubkey TEXT UNIQUE NOT NULL,            -- Публичный ключ друга
            name TEXT,                              -- Имя друга (опционально)
            download_count INTEGER DEFAULT 0,       -- Количество скачанных книг от этого друга
            last_download_at INTEGER,               -- Время последнего скачивания
            created_at INTEGER NOT NULL,            -- Время добавления в друзья
            updated_at INTEGER NOT NULL             -- Время последнего обновления
        );

        -- Создаем триггер для автоматического удаления неиспользуемых тегов
        CREATE TRIGGER IF NOT EXISTS delete_unused_tag_after_book_tag_delete
        AFTER DELETE ON book_tags
        FOR EACH ROW
        WHEN NOT EXISTS (SELECT 1 FROM book_tags WHERE tag_id = OLD.tag_id)
        BEGIN
            DELETE FROM tags WHERE id = OLD.tag_id;
        END;

    `)
	if err != nil {
		return fmt.Errorf("не удалось создать базовую схему: %w", err)
	}
	return nil
}

// sqliteDSN задаёт параметры для каждого соединения из пула.
// foreign_keys нужно включать для каждого соединения отдельно, иначе
// ON DELETE CASCADE в SQLite не работает.
func sqliteDSN(dbPath string) string {
	p := filepath.ToSlash(dbPath)
	// Для Windows-пути вида C:/... нужен ведущий слэш в URI-пути,
	// чтобы получить file:///C:/... (пустой authority), а не file://C:/...
	// где "C:" ошибочно трактуется как authority.
	if !strings.HasPrefix(p, "/") {
		p = "/" + p
	}
	u := url.URL{
		Scheme:   "file",
		Path:     p,
		RawQuery: "_foreign_keys=on&_journal_mode=WAL&_busy_timeout=5000&_synchronous=NORMAL",
	}
	return u.String()
}

// migrateBookAuthorsCascade пересоздаёт book_authors с ON DELETE CASCADE.
// Миграция идемпотентна и сохраняет все корректные связи.
func migrateBookAuthorsCascade(tx *sql.Tx) error {
	var tableSQL sql.NullString
	err := tx.QueryRow(`
		SELECT sql
		FROM sqlite_master
		WHERE type = 'table' AND name = 'book_authors'
	`).Scan(&tableSQL)
	if err == sql.ErrNoRows {
		return nil
	}
	if err != nil {
		return fmt.Errorf("не удалось прочитать схему book_authors: %w", err)
	}

	if strings.Contains(strings.ToUpper(tableSQL.String), "ON DELETE CASCADE") {
		return nil
	}

	logx.Debugln("БД: обновляю book_authors (добавляю ON DELETE CASCADE)")

	// Подсчитываем осиротевшие связи для лога; ошибка подсчёта не блокирует миграцию.
	var orphaned int
	if err := tx.QueryRow(`
		SELECT COUNT(*) FROM book_authors
		WHERE book_id NOT IN (SELECT id FROM books)
		   OR author_id NOT IN (SELECT id FROM authors)
	`).Scan(&orphaned); err == nil && orphaned > 0 {
		logx.Debugf("БД: будет пропущено осиротевших связей book_authors: %d", orphaned)
	}

	if _, err = tx.Exec(`DROP TABLE IF EXISTS book_authors_new`); err != nil {
		return err
	}
	if _, err = tx.Exec(`
		CREATE TABLE book_authors_new (
			book_id INTEGER,
			author_id INTEGER,
			FOREIGN KEY(book_id) REFERENCES books(id) ON DELETE CASCADE,
			FOREIGN KEY(author_id) REFERENCES authors(id) ON DELETE CASCADE,
			UNIQUE(book_id, author_id)
		)
	`); err != nil {
		return fmt.Errorf("не удалось создать новую book_authors: %w", err)
	}

	// Переносим только корректные связи: осиротевшие записи нельзя вставить
	// в таблицу с включёнными foreign keys, а DELETE на старой таблице может
	// падать в БД с повреждёнными/устаревшими триггерами.
	if _, err = tx.Exec(`
		INSERT OR IGNORE INTO book_authors_new (book_id, author_id)
		SELECT ba.book_id, ba.author_id
		FROM book_authors ba
		WHERE ba.book_id IN (SELECT id FROM books)
		  AND ba.author_id IN (SELECT id FROM authors)
	`); err != nil {
		return fmt.Errorf("не удалось перенести связи авторов: %w", err)
	}
	if _, err = tx.Exec(`DROP TABLE book_authors`); err != nil {
		return fmt.Errorf("не удалось удалить старую book_authors: %w", err)
	}
	if _, err = tx.Exec(`ALTER TABLE book_authors_new RENAME TO book_authors`); err != nil {
		return fmt.Errorf("не удалось переименовать book_authors_new: %w", err)
	}

	log.Println("БД: схема book_authors обновлена")
	return nil
}

// cleanupOrphanedRows удаляет связи, указывающие на несуществующие записи.
// Сами книги, авторы и теги не затрагиваются.
func cleanupOrphanedRows() error {
	statements := []struct {
		name  string
		query string
	}{
		{
			name: "book_authors",
			query: `
				DELETE FROM book_authors
				WHERE book_id NOT IN (SELECT id FROM books)
				   OR author_id NOT IN (SELECT id FROM authors)
			`,
		},
		{
			name: "book_tags",
			query: `
				DELETE FROM book_tags
				WHERE book_id NOT IN (SELECT id FROM books)
				   OR tag_id NOT IN (SELECT id FROM tags)
			`,
		},
		{
			name: "nostr_request_books",
			query: `
				DELETE FROM nostr_request_books
				WHERE request_id NOT IN (SELECT id FROM nostr_book_requests)
				   OR book_id NOT IN (SELECT id FROM books)
			`,
		},
		{
			name: "nostr_response_books",
			query: `
				DELETE FROM nostr_response_books
				WHERE response_id NOT IN (SELECT id FROM nostr_received_responses)
			`,
		},
	}

	for _, item := range statements {
		res, err := db.Exec(item.query)
		if err != nil {
			return fmt.Errorf("%s: %w", item.name, err)
		}
		if removed, _ := res.RowsAffected(); removed > 0 {
			log.Printf("БД: удалено осиротевших записей %s: %d", item.name, removed)
		}
	}

	// Ответ Nostr может остаться полезным, даже если локальная книга удалена.
	res, err := db.Exec(`
		UPDATE nostr_response_books
		SET book_id = NULL
		WHERE book_id IS NOT NULL
		  AND book_id NOT IN (SELECT id FROM books)
	`)
	if err != nil {
		return fmt.Errorf("nostr_response_books.book_id: %w", err)
	}
	if updated, _ := res.RowsAffected(); updated > 0 {
		log.Printf("БД: очищено ссылок nostr_response_books на удалённые книги: %d", updated)
	}

	return nil
}

// createIndexes добавляет индексы для часто используемых запросов.
func createIndexes() error {
	_, err := db.Exec(`
		CREATE INDEX IF NOT EXISTS idx_books_title_lower ON books(title_lower);
		CREATE INDEX IF NOT EXISTS idx_books_series_lower ON books(series_lower);
		CREATE INDEX IF NOT EXISTS idx_authors_full_name_lower ON authors(full_name_lower);
		CREATE INDEX IF NOT EXISTS idx_authors_last_name_lower ON authors(last_name_lower);
		CREATE INDEX IF NOT EXISTS idx_book_authors_author_id ON book_authors(author_id);
		CREATE INDEX IF NOT EXISTS idx_book_tags_tag_id ON book_tags(tag_id);
		CREATE INDEX IF NOT EXISTS idx_nostr_request_books_book_id ON nostr_request_books(book_id);
		CREATE INDEX IF NOT EXISTS idx_nostr_response_books_file_hash ON nostr_response_books(file_hash);
		CREATE INDEX IF NOT EXISTS idx_nostr_response_books_book_id ON nostr_response_books(book_id);
	`)
	if err != nil {
		return err
	}
	return nil
}

// verifyDatabaseSettings проверяет, что параметры SQLite применились.
func verifyDatabaseSettings() {
	var foreignKeys int
	if err := db.QueryRow("PRAGMA foreign_keys").Scan(&foreignKeys); err != nil {
		log.Printf("Предупреждение: не удалось проверить foreign_keys: %v", err)
		foreignKeys = -1
	}

	var journalMode string
	if err := db.QueryRow("PRAGMA journal_mode").Scan(&journalMode); err != nil {
		log.Printf("Предупреждение: не удалось проверить journal_mode: %v", err)
		journalMode = "unknown"
	}

	var busyTimeout int
	if err := db.QueryRow("PRAGMA busy_timeout").Scan(&busyTimeout); err != nil {
		log.Printf("Предупреждение: не удалось проверить busy_timeout: %v", err)
		busyTimeout = -1
	}

	log.Printf("SQLite: journal_mode=%s, foreign_keys=%d, busy_timeout=%dms", journalMode, foreignKeys, busyTimeout)

	if foreignKeys != 1 {
		log.Println("Предупреждение: foreign_keys выключены, каскадное удаление работать не будет")
	}
	if !strings.EqualFold(journalMode, "wal") {
		log.Println("Предупреждение: journal_mode не WAL")
	}
}

// relocateBookFiles обновляет устаревшие абсолютные пути к файлам книг.
// Если файл из БД не найден, но файл с таким же именем есть в текущем каталоге
// books, путь в БД заменяется на актуальный. Перед заменой содержимое файла
// сверяется с file_hash (и размером, если он известен), чтобы при одинаковых
// именах не привязать чужую книгу. Записи не удаляются.
func relocateBookFiles(rootPath string, cfg *config.Config) error {
	booksDir := cfg.GetBooksDirAbs(rootPath)

	rows, err := db.Query(`
		SELECT id, file_url, file_hash, file_size
		FROM books
		WHERE file_url IS NOT NULL AND file_url != ''
	`)
	if err != nil {
		return err
	}

	type bookFile struct {
		id   int
		url  string
		hash sql.NullString
		size sql.NullInt64
	}
	var missing []bookFile

	for rows.Next() {
		var item bookFile
		if err := rows.Scan(&item.id, &item.url, &item.hash, &item.size); err != nil {
			log.Printf("Предупреждение: не удалось прочитать путь книги: %v", err)
			continue
		}
		if _, err := os.Stat(item.url); err == nil {
			continue
		} else if !os.IsNotExist(err) {
			continue
		}
		missing = append(missing, item)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return err
	}
	rows.Close()

	updated := 0
	for _, item := range missing {
		candidate := filepath.Join(booksDir, filepath.Base(item.url))
		candidateInfo, err := os.Stat(candidate)
		if err != nil {
			continue
		}

		// Размер — быстрая проверка, хеш — надёжная. Если в БД нет ни того,
		// ни другого, безопаснее оставить путь как есть.
		if item.size.Valid && candidateInfo.Size() != item.size.Int64 {
			log.Printf("Предупреждение: файл %s не совпадает по размеру с книгой ID %d, путь не обновляю", candidate, item.id)
			continue
		}
		if item.hash.Valid && item.hash.String != "" {
			candidateHash, err := hashFile(candidate)
			if err != nil {
				log.Printf("Предупреждение: не удалось вычислить хеш %s: %v", candidate, err)
				continue
			}
			if !strings.EqualFold(candidateHash, item.hash.String) {
				log.Printf("Предупреждение: файл %s не совпадает по хешу с книгой ID %d, путь не обновляю", candidate, item.id)
				continue
			}
		} else if !item.size.Valid {
			log.Printf("Предупреждение: у книги ID %d нет хеша и размера, путь к файлу не обновляю", item.id)
			continue
		}

		if _, err := db.Exec("UPDATE books SET file_url = ? WHERE id = ?", candidate, item.id); err != nil {
			log.Printf("Предупреждение: не удалось обновить путь книги ID %d: %v", item.id, err)
			continue
		}
		updated++
	}

	if updated > 0 {
		log.Printf("Обновлено путей к файлам книг: %d", updated)
	}
	return nil
}

// hashFile вычисляет xxHash64 в том же формате, что scanner и web.
func hashFile(filePath string) (string, error) {
	file, err := os.Open(filePath)
	if err != nil {
		return "", err
	}
	defer file.Close()

	h := xxhash.New()
	if _, err := io.Copy(h, file); err != nil {
		return "", err
	}
	return fmt.Sprintf("%016x", h.Sum64()), nil
}
