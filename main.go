// main.go
package main

import (
	"context"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"
	"time"

	"turanga/config"
	"turanga/opds"
	"turanga/scanner"
	"turanga/web"
)

// version — версия программы. Меняйте её здесь; при сборке можно
// переопределить через -ldflags "-X main.version=...".
var version = "v0.4-"

// appDescription — краткое описание программы для справки.
const appDescription = "Turanga — OPDS-библиотека для домашней коллекции книг."

// printUsage выводит справку по ключам командной строки.
func printUsage(w io.Writer) {
	fmt.Fprintf(w, "%s\n\n", appDescription)
	fmt.Fprintf(w, "Использование: %s [ключ]\n\n", filepath.Base(os.Args[0]))
	fmt.Fprintln(w, "Ключи:")
	fmt.Fprintln(w, "  -V, --version   показать версию программы")
	fmt.Fprintln(w, "  -h, --help      показать эту справку")
}

func main() {
	for _, arg := range os.Args[1:] {
		switch arg {
		case "-h", "--help":
			printUsage(os.Stdout)
			return
		case "-V", "--version":
			fmt.Println(version)
			return
		default:
			fmt.Fprintf(os.Stderr, "Неизвестный ключ: %s\n\n", arg)
			printUsage(os.Stderr)
			os.Exit(2)
		}
	}

	// Определяем путь к директории исполняемого файла
	exePath, err := os.Executable()
	if err != nil {
		log.Fatalf("Не удалось определить путь к исполняемому файлу: %v", err)
	}
	rootPath := filepath.Dir(exePath)
	log.Printf("Turanga %s, каталог приложения: %s", version, rootPath)

	// При необходимости извлекаем встроенный веб-интерфейс рядом с бинарником.
	if err := web.EnsureEmbeddedWeb(rootPath); err != nil {
		log.Fatalf("Не удалось подготовить каталог web: %v", err)
	}

	// Загружаем конфигурацию рядом с исполняемым файлом.
	cfg, err := config.LoadConfig(filepath.Join(rootPath, config.DefaultConfigFile))
	if err != nil {
		log.Printf("Ошибка загрузки конфигурации: %v", err)
		cfg = config.DefaultConfig()
	}

	if err := cfg.Validate(); err != nil {
		log.Fatalf("Ошибка валидации конфигурации: %v", err)
	}

	config.SetGlobalConfig(cfg)
	log.Println("Используемая конфигурация:")
	log.Println(cfg.String())

	// Инициализируем базу данных
	initDB(rootPath)

	// После переноса каталога приложения абсолютные пути в БД могут устареть.
	// Пробуем найти книги по имени файла в актуальном каталоге books.
	if cfg.Debug {
		log.Println("Проверка путей к файлам книг...")
	}
	if err := relocateBookFiles(rootPath, cfg); err != nil {
		log.Printf("Предупреждение: не удалось обновить пути к файлам книг: %v", err)
	}

	// Передаем DB и конфигурацию в scanner
	scanner.SetDB(db)
	scanner.SetConfig(cfg)
	scanner.SetRootPath(rootPath)

	// Устанавливаем корневую директорию для OPDS
	opds.SetRootPath(rootPath)

	// Создаем экземпляр веб-интерфейса
	webInterface := web.NewWebInterface(db, cfg, rootPath, version)

	// Создаем обработчики OPDS
	bookHandler := opds.NewBookHandler(db, cfg)
	authorHandler := opds.NewAuthorHandler(db, cfg)
	seriesHandler := opds.NewSeriesHandler(db, cfg)
	tagHandler := opds.NewTagHandler(db, cfg)

	// Регистрируем все маршруты
	registerRoutes(webInterface, cfg, bookHandler, authorHandler, seriesHandler, tagHandler, rootPath)

	localHandler := webInterface.SecurityMiddleware(http.DefaultServeMux)

	// --- Локальный HTTP-сервер ---
	server := &http.Server{
		Addr:         fmt.Sprintf("%s:%d", cfg.GetBindAddr(), cfg.Port),
		Handler:      localHandler,
		ReadTimeout:  10 * time.Second,
		WriteTimeout: 0, // Не ограничиваем скачивание больших книг
		IdleTimeout:  120 * time.Second,
	}

	serverErr := make(chan error, 1)
	go func() {
		log.Printf("Веб-интерфейс и OPDS доступны на http://%s", server.Addr)
		serverErr <- server.ListenAndServe()
	}()

	// --- Graceful shutdown ---
	sigChan := make(chan os.Signal, 1)
	signal.Notify(sigChan, syscall.SIGINT, syscall.SIGTERM)

	select {
	case sig := <-sigChan:
		log.Printf("Получен сигнал завершения (%v), останавливаем сервер...", sig)
	case err := <-serverErr:
		if err != nil && err != http.ErrServerClosed {
			log.Printf("Ошибка HTTP-сервера: %v", err)
		}
	}

	shutdownCtx, shutdownCancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer shutdownCancel()
	if err := server.Shutdown(shutdownCtx); err != nil {
		log.Printf("Ошибка остановки HTTP-сервера: %v", err)
	}

	log.Println("Приложение завершено.")
}

// registerRoutes регистрирует все HTTP-маршруты приложения.
func registerRoutes(webInterface *web.WebInterface, cfg *config.Config, bookHandler *opds.BookHandler, authorHandler *opds.AuthorHandler, seriesHandler *opds.SeriesHandler, tagHandler *opds.TagHandler, rootPath string) {
	// Служебный статус: состояние базы данных
	http.HandleFunc("/status", webInterface.StatusHandler)

	// --- OPDS ---
	http.HandleFunc("/", opds.IndexHandler(webInterface, cfg))
	http.HandleFunc("/feed", opds.ShowOPDSCatalogHandler)
	http.HandleFunc("/books", bookHandler.BooksHandler)
	http.HandleFunc("/books/", bookHandler.BooksHandler)
	http.HandleFunc("/authors", authorHandler.AuthorsHandler)
	http.HandleFunc("/authors/", authorHandler.AuthorsHandler)
	http.HandleFunc("/series", seriesHandler.SeriesHandler)
	http.HandleFunc("/series/", seriesHandler.SeriesHandler)
	http.HandleFunc("/recent", bookHandler.RecentHandler)
	http.HandleFunc("/tags", tagHandler.TagsHandler)
	http.HandleFunc("/tags/", tagHandler.TagsHandler)
	http.HandleFunc("/opds-search/", opds.OPDSSearchHandler(webInterface))
	http.HandleFunc("/download/", webInterface.DownloadBookByHashHandler)
	// Совместимость со старыми OPDS-ссылками вида /opds-download/<id>/<имя>.
	http.HandleFunc("/opds-download/", opds.OPDSDownloadBookHandler(webInterface.GetDB(), rootPath))

	// --- Веб-интерфейс ---
	http.HandleFunc("/author/", webInterface.ShowAuthorHandler)
	http.HandleFunc("/s/", webInterface.ShowSeriesHandler)
	http.HandleFunc("/save/author/", webInterface.SaveAuthorHandler)
	http.HandleFunc("/save/series/", webInterface.SaveSeriesHandler)
	http.HandleFunc("/save/book/", webInterface.SaveBookFieldHandler)
	http.HandleFunc("/tag/", webInterface.ShowTagHandler)
	http.HandleFunc("/delete/book/", webInterface.DeleteBookHandler)
	http.HandleFunc("/upload", webInterface.UploadBookHandler)
	http.HandleFunc("/auth", webInterface.AuthHandler)
	http.HandleFunc("/logout", webInterface.LogoutHandler)
	http.HandleFunc("/revision", webInterface.RevisionHandler)
	http.HandleFunc("/revision/progress", webInterface.ProgressHandler)

	// Статические файлы
	staticDir := filepath.Join(rootPath, "web", "static")
	http.Handle("/static/", http.StripPrefix("/static/", http.FileServer(http.Dir(staticDir))))

	// Теги книги: POST, DELETE, GET /tags/book/{id}
	http.HandleFunc("/tags/book/", tagHandler.HandleTagBookRequest)

	// Identicon
	http.HandleFunc("/identicon/", webInterface.ShowIdenticon)

	// Страница деталей книги по file_hash
	http.HandleFunc("/book/", webInterface.ShowBookDetailsByHash)

	// Обложки
	coversDirAbs := filepath.Join(rootPath, "covers")
	http.Handle("/covers/", http.StripPrefix("/covers/", http.FileServer(http.Dir(coversDirAbs))))
}
