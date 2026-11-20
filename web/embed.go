// web/embed.go
package web

import (
	"embed"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
)

//go:embed all:templates all:static
var embeddedWeb embed.FS

// EnsureEmbeddedWeb извлекает встроенные ресурсы веб-интерфейса в каталог
// rootPath/web, если этого каталога ещё нет. Это позволяет запускать один
// бинарник без отдельной поставки каталога web/.
func EnsureEmbeddedWeb(rootPath string) error {
	webDir := filepath.Join(rootPath, "web")
	if _, err := os.Stat(webDir); err == nil {
		return nil
	} else if !os.IsNotExist(err) {
		return fmt.Errorf("проверка каталога web: %w", err)
	}

	if err := fs.WalkDir(embeddedWeb, ".", func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}

		dest := filepath.Join(webDir, path)
		if d.IsDir() {
			return os.MkdirAll(dest, 0o755)
		}

		data, err := embeddedWeb.ReadFile(path)
		if err != nil {
			return err
		}
		if err := os.MkdirAll(filepath.Dir(dest), 0o755); err != nil {
			return err
		}
		return os.WriteFile(dest, data, 0o644)
	}); err != nil {
		return fmt.Errorf("распаковка встроенного web в %s: %w", webDir, err)
	}

	return nil
}
