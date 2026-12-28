// main.go
package main

import (
	"context"
	"fmt"
	"io"
	"log"
	"math/rand"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"sync"
	"syscall"
	"time"

	"turanga/config"
	"turanga/i2p"
	"turanga/logx"
	"turanga/nostr"
	"turanga/opds"
	"turanga/scanner"
	"turanga/web"
)

// version — версия программы. Меняйте её здесь; при сборке можно
// переопределить через -ldflags "-X main.version=...".
var version = "v0.4.1"

// appDescription — краткое описание программы для справки.
const appDescription = "Turanga — OPDS-библиотека с обменом книгами через I2P и Nostr."

const (
	logFileName    = "turanga.log"
	oldLogFileName = "turanga.log.old"
)

// setupFileLogging направляет стандартный логгер одновременно в stdout и в
// turanga.log рядом с бинарником. Если лог уже есть, он переименовывается в
// turanga.log.old. Ошибка ротации не мешает продолжить писать лог в файл.
func setupFileLogging(rootPath string) (*os.File, error) {
	logPath := filepath.Join(rootPath, logFileName)
	oldPath := filepath.Join(rootPath, oldLogFileName)

	var rotatedTo string
	if _, err := os.Stat(logPath); err == nil {
		if err := os.Remove(oldPath); err != nil && !os.IsNotExist(err) {
			fmt.Fprintf(os.Stderr, "Не удалось удалить старый лог-файл %s: %v\n", oldPath, err)
		} else if err := os.Rename(logPath, oldPath); err != nil {
			fmt.Fprintf(os.Stderr, "Не удалось переименовать лог-файл %s: %v\n", logPath, err)
		} else {
			rotatedTo = oldPath
		}
	} else if !os.IsNotExist(err) {
		fmt.Fprintf(os.Stderr, "Ошибка при проверке лог-файла %s: %v\n", logPath, err)
	}

	logFile, err := os.OpenFile(logPath, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
	if err != nil {
		return nil, err
	}
	log.SetOutput(io.MultiWriter(os.Stdout, logFile))
	log.SetFlags(log.Ldate | log.Ltime | log.Lmicroseconds | log.Lshortfile)
	if rotatedTo != "" {
		log.Printf("Старый лог-файл переименован в %s", rotatedTo)
	}
	return logFile, nil
}

// printUsage выводит справку по ключам командной строки.
func printUsage(w io.Writer) {
	fmt.Fprintf(w, "%s\n\n", appDescription)
	fmt.Fprintf(w, "Использование: %s [ключ]\n\n", filepath.Base(os.Args[0]))
	fmt.Fprintln(w, "Ключи:")
	fmt.Fprintln(w, "  -V, --version   показать версию программы")
	fmt.Fprintln(w, "  -h, --help      показать эту справку")
}

// Параметры переподключения I2P
const (
	initialI2PDelay = 10 * time.Second
	maxI2PDelay     = 5 * time.Minute
)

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
	logFile, err := setupFileLogging(rootPath)
	if err != nil {
		fmt.Fprintf(os.Stderr, "Не удалось открыть файл лога %s: %v\n", filepath.Join(rootPath, logFileName), err)
	} else {
		defer func() { _ = logFile.Close() }()
		log.Printf("Лог пишется в %s", filepath.Join(rootPath, logFileName))
	}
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
	if cfg.Debug {
		log.Printf("[DEBUG] Используемая конфигурация:\n%s", cfg.String())
	}

	// Инициализируем базу данных
	initDB(rootPath)

	// После переноса каталога приложения абсолютные пути в БД могут устареть.
	// Пробуем найти книги по имени файла в актуальном каталоге books.
	if cfg.Debug {
		log.Println("[DEBUG] Проверка путей к файлам книг...")
	}
	if err := relocateBookFiles(rootPath, cfg); err != nil {
		log.Printf("Предупреждение: не удалось обновить пути к файлам книг: %v", err)
	}

	// Создаем контекст с отменой для управления жизненным циклом приложения
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	// Инициализируем Nostr клиент
	nostrClient, err := nostr.NewClient(cfg, db)
	if err != nil {
		log.Printf("Предупреждение: ошибка инициализации Nostr клиента: %v", err)
		nostrClient = nil
	}

	// Создаем I2P клиент
	i2pClient := i2p.NewClient(cfg.GetSAMAPIAddress(), "Turanga", cfg.Port, cfg)
	log.Printf("I2P клиент создан с именем туннеля: %s", i2pClient.GetTunnelName())

	// Передаем DB и конфигурацию в scanner
	scanner.SetDB(db)
	scanner.SetConfig(cfg)
	scanner.SetRootPath(rootPath)

	// Устанавливаем корневую директорию для OPDS
	opds.SetRootPath(rootPath)

	// Создаем экземпляр веб-интерфейса
	webInterface := web.NewWebInterface(db, cfg, nostrClient, i2pClient, rootPath, version)

	// Создаем обработчики OPDS
	bookHandler := opds.NewBookHandler(db, cfg)
	authorHandler := opds.NewAuthorHandler(db, cfg)
	seriesHandler := opds.NewSeriesHandler(db, cfg)
	tagHandler := opds.NewTagHandler(db, cfg)

	// Регистрируем все маршруты
	registerRoutes(webInterface, cfg, bookHandler, authorHandler, seriesHandler, tagHandler, rootPath)

	// Локальный HTTP-сервер и I2P-туннель используют общий набор маршрутов.
	// I2P-запросы помечаются отдельно, чтобы запретить первичную настройку
	// пароля с внешнего адреса.
	localHandler := webInterface.SecurityMiddleware(http.DefaultServeMux)
	i2pClient.SetHandler(web.MarkI2P(localHandler))

	var wg sync.WaitGroup

	// --- Nostr: подписка на запросы книг ---
	if nostrClient != nil && nostrClient.IsEnabled() {
		wg.Add(1)
		go func() {
			defer wg.Done()
			runNostrSubscriptionManager(ctx, nostrClient, cfg, i2pClient)
		}()
	} else if cfg.Debug {
		log.Println("[DEBUG] Nostr клиент не инициализирован или отключен, подписка пропущена")
	}

	// --- I2P: запуск туннеля с повторными попытками и надзором ---
	wg.Add(1)
	go func() {
		defer wg.Done()
		runI2PTunnel(ctx, i2pClient, cfg)
	}()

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

	cancel()

	shutdownCtx, shutdownCancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer shutdownCancel()
	if err := server.Shutdown(shutdownCtx); err != nil {
		log.Printf("Ошибка остановки HTTP-сервера: %v", err)
	}

	i2pClient.StopTunnel()

	// Ожидаем завершения фоновых сервисов с ограниченным таймаутом.
	done := make(chan struct{})
	go func() {
		wg.Wait()
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		log.Println("Таймаут ожидания завершения фоновых сервисов")
	}

	log.Println("Приложение завершено.")
}

// registerRoutes регистрирует все HTTP-маршруты приложения.
func registerRoutes(webInterface *web.WebInterface, cfg *config.Config, bookHandler *opds.BookHandler, authorHandler *opds.AuthorHandler, seriesHandler *opds.SeriesHandler, tagHandler *opds.TagHandler, rootPath string) {
	// Служебный статус: база данных и состояние I2P-туннеля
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
	http.HandleFunc("/request", func(w http.ResponseWriter, r *http.Request) {
		switch r.Method {
		case http.MethodGet:
			webInterface.ShowRequestFormHandler(w, r)
		case http.MethodPost:
			webInterface.HandleRequestFormHandler(w, r)
		default:
			http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		}
	})
	http.HandleFunc("/blacklist/add", webInterface.AddToBlacklistHandler)
	http.HandleFunc("/request/check-updates", func(w http.ResponseWriter, r *http.Request) {
		webInterface.CheckUpdatesHandler(w, r)
	})
	http.HandleFunc("/request/check-updates-detailed", func(w http.ResponseWriter, r *http.Request) {
		webInterface.CheckUpdatesDetailedHandler(w, r)
	})
	http.HandleFunc("/request/response-count", func(w http.ResponseWriter, r *http.Request) {
		webInterface.ResponseCountHandler(w, r)
	})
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

	// Запрос книги через Nostr
	http.HandleFunc("/request/book/", webInterface.RequestBookViaNostrHandler)

	// Скачивание книги через I2P
	http.HandleFunc("/request/download-from-i2p", webInterface.DownloadBookFromI2PHandler)
}

// runI2PTunnel запускает и поддерживает I2P-туннель, перезапуская его при сбоях.
// StartTunnel блокируется на время работы туннеля, поэтому эта функция также
// выполняет роль надзора за состоянием после успешного старта.
func runI2PTunnel(ctx context.Context, client *i2p.Client, cfg *config.Config) {
	delay := initialI2PDelay
	const stableRunThreshold = 2 * time.Minute

	for {
		select {
		case <-ctx.Done():
			return
		default:
		}

		logx.DebugfWith(cfg != nil && cfg.Debug, "Попытка запуска I2P туннеля...")
		startedAt := time.Now()
		err := client.StartTunnel(ctx)

		// Штатная остановка приложения.
		if ctx.Err() != nil {
			return
		}
		// StartTunnel возвращает nil при штатной остановке.
		if err == nil {
			return
		}

		log.Printf("I2P туннель остановлен с ошибкой: %v", err)

		// Если туннель проработал достаточно долго, считаем сбой временным и
		// сбрасываем backoff.
		if time.Since(startedAt) >= stableRunThreshold {
			delay = initialI2PDelay
		}

		wait := jitteredDelay(delay, maxI2PDelay)
		logx.DebugfWith(cfg != nil && cfg.Debug, "Повторная попытка запуска I2P через %v...", wait)
		select {
		case <-time.After(wait):
			delay *= 2
			if delay > maxI2PDelay {
				delay = maxI2PDelay
			}
		case <-ctx.Done():
			return
		}
	}
}

func jitteredDelay(base, max time.Duration) time.Duration {
	if base <= 0 {
		return base
	}
	d := base + time.Duration(rand.Int63n(int64(base/4+1)))
	if d > max {
		d = max
	}
	return d
}

// runNostrSubscriptionManager запускает подписки Nostr и управляет их жизненным циклом.
// Переподключение к отдельным релеям выполняется внутри SubscriptionManager;
// здесь обеспечиваются управляемый запуск, периодическая очистка и корректная остановка.
func runNostrSubscriptionManager(ctx context.Context, nostrClient *nostr.Client, cfg *config.Config, i2pClient *i2p.Client) {
	subManager := nostr.NewSubscriptionManager(nostrClient, cfg, db, i2pClient)
	stopCh, err := subManager.Start(ctx)
	if err != nil {
		log.Printf("Nostr Subscription Manager: ошибка запуска: %v", err)
		return
	}
	if stopCh == nil {
		// Подписка не запущена (клиент отключен/не настроен).
		return
	}

	var cleanupWG sync.WaitGroup
	cleanupWG.Add(1)
	go func() {
		defer cleanupWG.Done()

		// Первая очистка вскоре после старта, затем периодически.
		select {
		case <-time.After(1 * time.Minute):
			subManager.CleanupOldEvents()
		case <-ctx.Done():
			return
		}

		ticker := time.NewTicker(1 * time.Hour)
		defer ticker.Stop()
		for {
			select {
			case <-ticker.C:
				subManager.CleanupOldEvents()
			case <-ctx.Done():
				return
			}
		}
	}()

	<-ctx.Done()
	close(stopCh)
	cleanupWG.Wait()
	subManager.Wait()
}
