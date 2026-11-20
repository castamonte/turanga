// scanner/archive.go
package scanner

import (
	"archive/zip"
	"bytes"
	"fmt"
	"image"
	"io"
	"os"
)

// Ограничения на содержимое zip-архивов защищают от zip-bomb: маленький
// архив может разворачиваться в гигабайты и исчерпать диск или память.
const (
	maxArchiveEntries     = 10000
	maxArchiveEntrySize   = 128 << 20 // 128 MiB на один файл внутри архива
	maxArchiveTotalSize   = 512 << 20 // 512 MiB суммарно по архиву
	maxArchiveOPFSize     = 8 << 20   // 8 MiB на content.opf/container.xml
	maxArchiveCoverSize   = 32 << 20  // 32 MiB на файл обложки
	maxArchiveImagePixels = 50_000_000
)

// validateZipArchive проверяет количество и заявленный распакованный размер
// файлов архива. Значения из заголовков используются как быстрая проверка,
// а все чтения дополнительно ограничиваются через io.LimitReader.
func validateZipArchive(reader *zip.Reader) error {
	if reader == nil {
		return fmt.Errorf("архив не открыт")
	}
	if len(reader.File) > maxArchiveEntries {
		return fmt.Errorf("слишком много файлов в архиве: %d (максимум %d)", len(reader.File), maxArchiveEntries)
	}

	var total uint64
	for _, file := range reader.File {
		if file.UncompressedSize64 > maxArchiveEntrySize {
			return fmt.Errorf("файл %q в архиве слишком большой: %d байт", file.Name, file.UncompressedSize64)
		}
		total += file.UncompressedSize64
		if total > maxArchiveTotalSize {
			return fmt.Errorf("распакованный архив слишком большой: больше %d байт", maxArchiveTotalSize)
		}
	}
	return nil
}

// readZipEntryLimited читает файл из архива с жёстким ограничением размера.
// Ограничение действует даже если заголовок архива занижает размер.
func readZipEntryLimited(file *zip.File, limit int64) ([]byte, error) {
	if file.UncompressedSize64 > uint64(limit) {
		return nil, fmt.Errorf("файл %q в архиве слишком большой: %d байт", file.Name, file.UncompressedSize64)
	}

	rc, err := file.Open()
	if err != nil {
		return nil, err
	}
	defer rc.Close()

	data, err := io.ReadAll(io.LimitReader(rc, limit+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > limit {
		return nil, fmt.Errorf("файл %q в архиве превышает лимит %d байт", file.Name, limit)
	}
	return data, nil
}

// copyZipEntryLimited распаковывает один файл архива в dst, не читая больше
// limit байт. При ошибке частично созданный файл удаляется.
func copyZipEntryLimited(file *zip.File, dst string, limit int64) error {
	if file.UncompressedSize64 > uint64(limit) {
		return fmt.Errorf("файл %q в архиве слишком большой: %d байт", file.Name, file.UncompressedSize64)
	}

	rc, err := file.Open()
	if err != nil {
		return err
	}
	defer rc.Close()

	out, err := os.Create(dst)
	if err != nil {
		return err
	}

	limited := &io.LimitedReader{R: rc, N: limit + 1}
	written, copyErr := io.Copy(out, limited)
	closeErr := out.Close()

	if copyErr != nil {
		os.Remove(dst)
		return copyErr
	}
	if closeErr != nil {
		os.Remove(dst)
		return closeErr
	}
	if written > limit {
		os.Remove(dst)
		return fmt.Errorf("файл %q в архиве превышает лимит %d байт", file.Name, limit)
	}
	return nil
}

// decodeImageData декодирует изображение, предварительно проверяя его размер
// в пикселях. Это защищает от изображений-бомб, которые при крошечном размере
// файла требуют гигабайты памяти при декодировании.
func decodeImageData(data []byte) (image.Image, string, error) {
	if len(data) == 0 {
		return nil, "", fmt.Errorf("пустые данные изображения")
	}
	if len(data) > maxArchiveCoverSize {
		return nil, "", fmt.Errorf("изображение слишком большое: %d байт", len(data))
	}

	imageConfig, format, err := image.DecodeConfig(bytes.NewReader(data))
	if err != nil {
		return nil, format, err
	}
	if imageConfig.Width <= 0 || imageConfig.Height <= 0 {
		return nil, format, fmt.Errorf("некорректный размер изображения: %dx%d", imageConfig.Width, imageConfig.Height)
	}
	if int64(imageConfig.Width)*int64(imageConfig.Height) > maxArchiveImagePixels {
		return nil, format, fmt.Errorf("изображение слишком большое: %dx%d пикселей", imageConfig.Width, imageConfig.Height)
	}

	img, _, err := image.Decode(bytes.NewReader(data))
	return img, format, err
}
