package scanner

import (
	"archive/zip"
	"bytes"
	"encoding/binary"
	"hash/crc32"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func writeTestArchive(t *testing.T, name string, content []byte) string {
	t.Helper()

	path := filepath.Join(t.TempDir(), "test.zip")
	file, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()

	writer := zip.NewWriter(file)
	entry, err := writer.Create(name)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := entry.Write(content); err != nil {
		t.Fatal(err)
	}
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestReadZipEntryLimited(t *testing.T) {
	path := writeTestArchive(t, "book.fb2", bytes.Repeat([]byte("a"), 1024))
	reader, err := zip.OpenReader(path)
	if err != nil {
		t.Fatal(err)
	}
	defer reader.Close()

	if err := validateZipArchive(&reader.Reader); err != nil {
		t.Fatalf("valid archive rejected: %v", err)
	}

	if _, err := readZipEntryLimited(reader.File[0], 100); err == nil {
		t.Fatal("entry larger than the limit must be rejected")
	}

	data, err := readZipEntryLimited(reader.File[0], 2048)
	if err != nil {
		t.Fatal(err)
	}
	if len(data) != 1024 {
		t.Fatalf("read %d bytes, want 1024", len(data))
	}
}

func TestCopyZipEntryLimited(t *testing.T) {
	path := writeTestArchive(t, "book.fb2", bytes.Repeat([]byte("a"), 1024))
	reader, err := zip.OpenReader(path)
	if err != nil {
		t.Fatal(err)
	}
	defer reader.Close()

	dst := filepath.Join(t.TempDir(), "book.fb2")
	if err := copyZipEntryLimited(reader.File[0], dst, 100); err == nil {
		t.Fatal("entry larger than the limit must be rejected")
	}
	if _, err := os.Stat(dst); !os.IsNotExist(err) {
		t.Fatalf("partial file was left after failed extraction: %v", err)
	}

	if err := copyZipEntryLimited(reader.File[0], dst, 2048); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(dst)
	if err != nil {
		t.Fatal(err)
	}
	if info.Size() != 1024 {
		t.Fatalf("extracted size = %d, want 1024", info.Size())
	}
}

func TestDecodeImageDataRejectsPixelBomb(t *testing.T) {
	// IHDR с огромными размерами: файл крошечный, но при декодировании
	// потребовал бы десятки гигабайт памяти.
	data := pngWithDimensions(t, 100000, 100000)
	if _, _, err := decodeImageData(data); err == nil {
		t.Fatal("pixel bomb must be rejected")
	} else if !strings.Contains(err.Error(), "слишком большое") {
		t.Fatalf("unexpected error: %v", err)
	}
}

func pngWithDimensions(t *testing.T, width, height uint32) []byte {
	t.Helper()

	var buf bytes.Buffer
	buf.Write([]byte{0x89, 'P', 'N', 'G', '\r', '\n', 0x1a, '\n'})

	ihdr := make([]byte, 13)
	binary.BigEndian.PutUint32(ihdr[0:4], width)
	binary.BigEndian.PutUint32(ihdr[4:8], height)
	ihdr[8] = 8 // bit depth
	ihdr[9] = 6 // RGBA

	var chunk bytes.Buffer
	chunk.Write([]byte{0, 0, 0, 13})
	chunk.WriteString("IHDR")
	chunk.Write(ihdr)
	crc := crc32.ChecksumIEEE(append([]byte("IHDR"), ihdr...))
	binary.Write(&chunk, binary.BigEndian, crc)
	buf.Write(chunk.Bytes())

	return buf.Bytes()
}
