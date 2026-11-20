package scanner

import (
	"database/sql"
	"fmt"
	"log"
	"regexp"
	"strings"
)

// NormalizeName убирает ведущие/ведомые и повторяющиеся пробелы.
// Используется для имён авторов и названий серий.
func NormalizeName(s string) string {
	return strings.Join(strings.Fields(s), " ")
}

// NormalizeAuthorNames нормализует каждое имя, отбрасывает пустые и
// повторяющиеся (без учёта регистра) имена из списка через запятую.
func NormalizeAuthorNames(s string) string {
	parts := strings.Split(s, ",")
	out := make([]string, 0, len(parts))
	seen := make(map[string]bool, len(parts))
	for _, part := range parts {
		name := NormalizeName(part)
		if name == "" {
			continue
		}
		key := strings.ToLower(name)
		if seen[key] {
			continue
		}
		seen[key] = true
		out = append(out, name)
	}
	return strings.Join(out, ", ")
}

// NormalizeSeriesName нормализует название серии так же, как имя автора.
func NormalizeSeriesName(s string) string {
	return NormalizeName(s)
}

var (
	seriesFractionRE = regexp.MustCompile(`^(\d+)\s*/\s*\d+$`)
	seriesWordRE     = regexp.MustCompile(`(?i)^(?:том|vol\.?|volume|chapter|ч\.?|part)\s*[:.\-]?\s*(\d+)$`)
)

// NormalizeSeriesNumber приводит простые числовые номера серий к одному
// виду: "02" -> "2", "2 / 10" -> "2", "Том 3" -> "3". Остальные значения
// (например, "2 том" или "volume 2") сохраняются как есть.
func NormalizeSeriesNumber(s string) string {
	s = NormalizeName(s)
	if s == "" {
		return ""
	}
	if m := seriesFractionRE.FindStringSubmatch(s); m != nil {
		return stripLeadingZeros(m[1])
	}
	if m := seriesWordRE.FindStringSubmatch(s); m != nil {
		return stripLeadingZeros(m[1])
	}
	if allDigits(s) {
		return stripLeadingZeros(s)
	}
	return s
}

func stripLeadingZeros(s string) string {
	trimmed := strings.TrimLeft(s, "0")
	if trimmed == "" {
		return "0"
	}
	return trimmed
}

func allDigits(s string) bool {
	for _, r := range s {
		if r < '0' || r > '9' {
			return false
		}
	}
	return true
}

// AuthorLastNameLower возвращает нижний регистр последнего слова имени —
// значение для колонки last_name_lower.
func AuthorLastNameLower(name string) string {
	parts := strings.Fields(name)
	if len(parts) == 0 {
		return ""
	}
	return strings.ToLower(parts[len(parts)-1])
}

// NormalizeAuthorsAndSeries нормализует авторов и серии уже существующих
// книг: приводит строки к единому виду и объединяет дубликатов авторов.
func NormalizeAuthorsAndSeries() error {
	if db == nil {
		return fmt.Errorf("база данных не инициализирована")
	}

	tx, err := db.Begin()
	if err != nil {
		return fmt.Errorf("не удалось начать нормализацию: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	rows, err := tx.Query("SELECT id, series, series_number, series_lower FROM books")
	if err != nil {
		return fmt.Errorf("не удалось прочитать книги: %w", err)
	}
	type bookRow struct {
		id             int
		series, number sql.NullString
		seriesLower    sql.NullString
	}
	var books []bookRow
	for rows.Next() {
		var b bookRow
		if err := rows.Scan(&b.id, &b.series, &b.number, &b.seriesLower); err != nil {
			_ = rows.Close()
			return fmt.Errorf("не удалось прочитать книгу: %w", err)
		}
		books = append(books, b)
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		return fmt.Errorf("ошибка чтения книг: %w", err)
	}
	_ = rows.Close()

	updatedBooks := 0
	for _, b := range books {
		series := NormalizeSeriesName(b.series.String)
		number := NormalizeSeriesNumber(b.number.String)
		lower := strings.ToLower(series)
		if series == b.series.String && number == b.number.String && lower == b.seriesLower.String {
			continue
		}
		if _, err := tx.Exec("UPDATE books SET series = ?, series_number = ?, series_lower = ? WHERE id = ?",
			series, number, lower, b.id); err != nil {
			return fmt.Errorf("не удалось нормализовать книгу %d: %w", b.id, err)
		}
		updatedBooks++
	}

	type authorRow struct {
		id                           int
		originalName, fullName       string
		fullNameLower, lastNameLower sql.NullString
	}
	rows, err = tx.Query("SELECT id, full_name, full_name_lower, last_name_lower FROM authors ORDER BY id")
	if err != nil {
		return fmt.Errorf("не удалось прочитать авторов: %w", err)
	}
	var authors []authorRow
	for rows.Next() {
		var a authorRow
		if err := rows.Scan(&a.id, &a.originalName, &a.fullNameLower, &a.lastNameLower); err != nil {
			_ = rows.Close()
			return fmt.Errorf("не удалось прочитать автора: %w", err)
		}
		authors = append(authors, a)
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		return fmt.Errorf("ошибка чтения авторов: %w", err)
	}
	_ = rows.Close()

	byKey := make(map[string][]authorRow)
	for _, a := range authors {
		name := NormalizeName(a.originalName)
		if name == "" {
			continue
		}
		a.fullName = name
		if a.originalName == "" {
			a.originalName = name
		}
		byKey[strings.ToLower(name)] = append(byKey[strings.ToLower(name)], a)
	}

	merged, updatedAuthors := 0, 0
	for _, group := range byKey {
		if len(group) == 0 {
			continue
		}
		canonical := group[0]
		for _, a := range group {
			if a.id == canonical.id {
				continue
			}
			// Убираем пересекающиеся связи, чтобы не нарушить UNIQUE(book_id, author_id).
			if _, err := tx.Exec(`DELETE FROM book_authors WHERE author_id = ? AND book_id IN
				(SELECT book_id FROM book_authors WHERE author_id = ?)`, a.id, canonical.id); err != nil {
				return fmt.Errorf("не удалось убрать дублирующие связи автора %d: %w", a.id, err)
			}
			if _, err := tx.Exec("UPDATE book_authors SET author_id = ? WHERE author_id = ?", canonical.id, a.id); err != nil {
				return fmt.Errorf("не удалось перенести связи автора %d: %w", a.id, err)
			}
			if _, err := tx.Exec("DELETE FROM authors WHERE id = ?", a.id); err != nil {
				return fmt.Errorf("не удалось удалить дубликат автора %d: %w", a.id, err)
			}
			merged++
		}

		name := canonical.fullName
		lower := strings.ToLower(name)
		last := AuthorLastNameLower(name)
		if name != canonical.originalName || lower != canonical.fullNameLower.String || last != canonical.lastNameLower.String {
			if _, err := tx.Exec("UPDATE authors SET full_name = ?, full_name_lower = ?, last_name_lower = ? WHERE id = ?",
				name, lower, last, canonical.id); err != nil {
				return fmt.Errorf("не удалось нормализовать автора %d: %w", canonical.id, err)
			}
			updatedAuthors++
		}
	}

	if err := tx.Commit(); err != nil {
		return fmt.Errorf("не удалось зафиксировать нормализацию: %w", err)
	}

	log.Printf("Нормализация метаданных завершена: книг обновлено %d, авторов объединено %d, авторов обновлено %d",
		updatedBooks, merged, updatedAuthors)
	return nil
}
