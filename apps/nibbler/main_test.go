package main

import (
	"os"
	"path/filepath"
	"testing"

	"turanga/scanner"
)

func TestImportSiblingAnnotation(t *testing.T) {
	root := t.TempDir()
	scanner.SetRootPath(root)
	t.Cleanup(func() { scanner.SetRootPath("") })

	book := filepath.Join(root, "book.fb2")
	if err := os.WriteFile(book, []byte("book"), 0644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "annotation.txt"), []byte("  Аннотация из sidecar  \n"), 0644); err != nil {
		t.Fatal(err)
	}

	imported, err := importSiblingAnnotation(book, "testhash")
	if err != nil {
		t.Fatalf("importSiblingAnnotation: %v", err)
	}
	if !imported {
		t.Fatal("expected sibling annotation to be imported")
	}

	got, err := os.ReadFile(filepath.Join(root, "notes", "testhash.txt"))
	if err != nil {
		t.Fatalf("annotation file not created: %v", err)
	}
	if want := "Аннотация из sidecar"; string(got) != want {
		t.Fatalf("annotation = %q, want %q", got, want)
	}
}

func TestImportSiblingAnnotationFallbackNames(t *testing.T) {
	for _, name := range []string{"book.annotation.txt", "book.txt"} {
		t.Run(name, func(t *testing.T) {
			root := t.TempDir()
			scanner.SetRootPath(root)
			t.Cleanup(func() { scanner.SetRootPath("") })

			book := filepath.Join(root, "book.fb2")
			if err := os.WriteFile(book, []byte("book"), 0644); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(root, name), []byte("text"), 0644); err != nil {
				t.Fatal(err)
			}

			imported, err := importSiblingAnnotation(book, "hash")
			if err != nil || !imported {
				t.Fatalf("importSiblingAnnotation: imported=%v err=%v", imported, err)
			}
			if _, err := os.Stat(filepath.Join(root, "notes", "hash.txt")); err != nil {
				t.Fatalf("annotation file not created: %v", err)
			}
		})
	}
}

func TestImportSiblingAnnotationMissingAndEmpty(t *testing.T) {
	root := t.TempDir()
	scanner.SetRootPath(root)
	t.Cleanup(func() { scanner.SetRootPath("") })

	book := filepath.Join(root, "book.fb2")
	if err := os.WriteFile(book, []byte("book"), 0644); err != nil {
		t.Fatal(err)
	}

	imported, err := importSiblingAnnotation(book, "hash")
	if err != nil || imported {
		t.Fatalf("missing annotation: imported=%v err=%v", imported, err)
	}

	if err := os.WriteFile(filepath.Join(root, "annotation.txt"), []byte("  \n"), 0644); err != nil {
		t.Fatal(err)
	}
	imported, err = importSiblingAnnotation(book, "hash")
	if err != nil || imported {
		t.Fatalf("empty annotation: imported=%v err=%v", imported, err)
	}
	if _, err := os.Stat(filepath.Join(root, "notes", "hash.txt")); !os.IsNotExist(err) {
		t.Fatalf("empty annotation must not create a note file, stat err=%v", err)
	}
}
