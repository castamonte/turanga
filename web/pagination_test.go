package web

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestParsePageParams(t *testing.T) {
	tests := []struct {
		name        string
		target      string
		configValue int
		wantPage    int
		wantPerPage int
	}{
		{name: "defaults", target: "/", configValue: 60, wantPage: 1, wantPerPage: 60},
		{name: "custom per page", target: "/?page=3&per_page=24", configValue: 60, wantPage: 3, wantPerPage: 24},
		{name: "invalid page", target: "/?page=zero&per_page=24", configValue: 60, wantPage: 1, wantPerPage: 24},
		{name: "negative page", target: "/?page=-2", configValue: 60, wantPage: 1, wantPerPage: 60},
		{name: "invalid per page", target: "/?per_page=abc", configValue: 60, wantPage: 1, wantPerPage: 60},
		{name: "zero per page", target: "/?per_page=0", configValue: 60, wantPage: 1, wantPerPage: 60},
		{name: "negative per page", target: "/?per_page=-5", configValue: 60, wantPage: 1, wantPerPage: 60},
		{name: "too small", target: "/?per_page=1", configValue: 60, wantPage: 1, wantPerPage: 1},
		{name: "too large", target: "/?per_page=9999", configValue: 60, wantPage: 1, wantPerPage: maxWebPerPage},
		{name: "fallback config", target: "/", configValue: 0, wantPage: 1, wantPerPage: defaultWebPerPage},
		{name: "negative config", target: "/", configValue: -10, wantPage: 1, wantPerPage: defaultWebPerPage},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			request := httptest.NewRequest("GET", tt.target, nil)
			page, perPage := parsePageParams(request, tt.configValue)
			if page != tt.wantPage || perPage != tt.wantPerPage {
				t.Fatalf("parsePageParams(%q, %d) = (%d, %d), want (%d, %d)",
					tt.target, tt.configValue, page, perPage, tt.wantPage, tt.wantPerPage)
			}
		})
	}
}

func TestParseCatalogRange(t *testing.T) {
	tests := []struct {
		name         string
		target       string
		page         int
		perPage      int
		wantOffset   int
		wantLimit    int
		wantFragment bool
	}{
		{name: "plain page", target: "/", page: 3, perPage: 20, wantOffset: 40, wantLimit: 20},
		{name: "fragment", target: "/?format=fragment&offset=15&limit=10", page: 1, perPage: 60, wantOffset: 15, wantLimit: 10, wantFragment: true},
		{name: "fragment without params", target: "/?format=fragment", page: 1, perPage: 60, wantOffset: 0, wantLimit: 60, wantFragment: true},
		{name: "fragment negative offset", target: "/?format=fragment&offset=-5&limit=10", page: 1, perPage: 60, wantOffset: 0, wantLimit: 10, wantFragment: true},
		{name: "fragment clamps limit", target: "/?format=fragment&offset=0&limit=9999", page: 1, perPage: 60, wantOffset: 0, wantLimit: maxWebPerPage, wantFragment: true},
		{name: "page ignored for fragment", target: "/?format=fragment&page=9&offset=5&limit=3", page: 9, perPage: 60, wantOffset: 5, wantLimit: 3, wantFragment: true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			request := httptest.NewRequest("GET", tt.target, nil)
			offset, limit, fragment := parseCatalogRange(request, tt.page, tt.perPage)
			if offset != tt.wantOffset || limit != tt.wantLimit || fragment != tt.wantFragment {
				t.Fatalf("parseCatalogRange(%q) = (%d, %d, %t), want (%d, %d, %t)",
					tt.target, offset, limit, fragment, tt.wantOffset, tt.wantLimit, tt.wantFragment)
			}
		})
	}
}

func TestClampPage(t *testing.T) {
	tests := []struct {
		name       string
		page       int
		perPage    int
		total      int
		wantPage   int
		wantOffset int
	}{
		{name: "empty library", page: 5, perPage: 20, total: 0, wantPage: 1, wantOffset: 0},
		{name: "first page", page: 1, perPage: 20, total: 100, wantPage: 1, wantOffset: 0},
		{name: "middle page", page: 3, perPage: 20, total: 100, wantPage: 3, wantOffset: 40},
		{name: "last page", page: 5, perPage: 20, total: 100, wantPage: 5, wantOffset: 80},
		{name: "past the end", page: 99, perPage: 20, total: 100, wantPage: 5, wantOffset: 80},
		{name: "partial last page", page: 9, perPage: 20, total: 101, wantPage: 6, wantOffset: 100},
		{name: "page zero", page: 0, perPage: 20, total: 100, wantPage: 1, wantOffset: 0},
		{name: "negative page", page: -3, perPage: 20, total: 100, wantPage: 1, wantOffset: 0},
		{name: "zero per page", page: 2, perPage: 0, total: 100, wantPage: 2, wantOffset: 60},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			page, offset := clampPage(tt.page, tt.perPage, tt.total)
			if page != tt.wantPage || offset != tt.wantOffset {
				t.Fatalf("clampPage(%d, %d, %d) = (%d, %d), want (%d, %d)",
					tt.page, tt.perPage, tt.total, page, offset, tt.wantPage, tt.wantOffset)
			}
		})
	}
}

func TestCatalogRendersPerPageAndClampsPage(t *testing.T) {
	w, _ := newUploadTestInterface(t)
	w.rootPath = ".."

	if _, err := w.db.Exec(`
		CREATE TABLE tags (id INTEGER PRIMARY KEY, name TEXT);
		CREATE TABLE book_tags (book_id INTEGER, tag_id INTEGER);
	`); err != nil {
		t.Fatal(err)
	}

	for i := 1; i <= 5; i++ {
		if _, err := w.db.Exec(`
			INSERT INTO books (title, title_lower, file_type, file_hash)
			VALUES (?, ?, 'fb2', ?)
		`, fmt.Sprintf("Книга %d", i), fmt.Sprintf("книга %d", i), fmt.Sprintf("hash%d", i)); err != nil {
			t.Fatal(err)
		}
	}

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/?per_page=2&page=99", nil)
	w.ShowWebInterface(rec, req, w.config)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want %d: %s", rec.Code, http.StatusOK, rec.Body.String())
	}

	body := rec.Body.String()
	for _, want := range []string{
		`data-page-total="5"`,
		`data-page-current="3"`,
		`data-page-per="2"`,
		`per_page=2`,
	} {
		if !strings.Contains(body, want) {
			t.Fatalf("catalog response does not contain %q", want)
		}
	}
}

func TestCatalogFragmentReturnsOnlyRequestedCards(t *testing.T) {
	w, _ := newUploadTestInterface(t)
	w.rootPath = ".."

	if _, err := w.db.Exec(`
		CREATE TABLE tags (id INTEGER PRIMARY KEY, name TEXT);
		CREATE TABLE book_tags (book_id INTEGER, tag_id INTEGER);
	`); err != nil {
		t.Fatal(err)
	}

	for i := 1; i <= 6; i++ {
		if _, err := w.db.Exec(`
			INSERT INTO books (title, title_lower, file_type, file_hash)
			VALUES (?, ?, 'fb2', ?)
		`, fmt.Sprintf("Book %d", i), fmt.Sprintf("book %d", i), fmt.Sprintf("hash%d", i)); err != nil {
			t.Fatal(err)
		}
	}

	tests := []struct {
		name    string
		target  string
		want    []string
		absent  []string
		wantNum int
	}{
		{
			name:    "offset and limit",
			target:  "/?format=fragment&offset=1&limit=2",
			want:    []string{"Book 5", "Book 4"},
			absent:  []string{"Book 6", "Book 3", "<html"},
			wantNum: 2,
		},
		{
			name:    "search is preserved",
			target:  "/?q=Book+5&format=fragment&offset=0&limit=2",
			want:    []string{"Book 5"},
			absent:  []string{"Book 4", "<html"},
			wantNum: 1,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			rec := httptest.NewRecorder()
			req := httptest.NewRequest(http.MethodGet, tt.target, nil)
			w.ShowWebInterface(rec, req, w.config)

			if rec.Code != http.StatusOK {
				t.Fatalf("status = %d, want %d: %s", rec.Code, http.StatusOK, rec.Body.String())
			}
			if got := rec.Header().Get("X-Turanga-Catalog-Fragment"); got != "1" {
				t.Fatalf("X-Turanga-Catalog-Fragment = %q, want %q", got, "1")
			}

			body := rec.Body.String()
			if got := strings.Count(body, `class="book-card-wrapper"`); got != tt.wantNum {
				t.Fatalf("got %d cards, want %d: %s", got, tt.wantNum, body)
			}
			for _, want := range tt.want {
				if !strings.Contains(body, want) {
					t.Fatalf("fragment does not contain %q: %s", want, body)
				}
			}
			for _, absent := range tt.absent {
				if strings.Contains(body, absent) {
					t.Fatalf("fragment unexpectedly contains %q: %s", absent, body)
				}
			}
		})
	}
}

func TestCatalogRendersLoadMoreButton(t *testing.T) {
	w, _ := newUploadTestInterface(t)
	w.rootPath = ".."

	if _, err := w.db.Exec(`
		CREATE TABLE tags (id INTEGER PRIMARY KEY, name TEXT);
		CREATE TABLE book_tags (book_id INTEGER, tag_id INTEGER);
	`); err != nil {
		t.Fatal(err)
	}

	for i := 1; i <= 3; i++ {
		if _, err := w.db.Exec(`
			INSERT INTO books (title, title_lower, file_type, file_hash)
			VALUES (?, ?, 'fb2', ?)
		`, fmt.Sprintf("Book %d", i), fmt.Sprintf("book %d", i), fmt.Sprintf("hash%d", i)); err != nil {
			t.Fatal(err)
		}
	}

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/?per_page=2", nil)
	w.ShowWebInterface(rec, req, w.config)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want %d: %s", rec.Code, http.StatusOK, rec.Body.String())
	}

	body := rec.Body.String()
	for _, want := range []string{
		`id="catalog-books-grid"`,
		`id="load-more-books"`,
		`>Ещё<`,
		`/static/load-more.js`,
	} {
		if !strings.Contains(body, want) {
			t.Fatalf("catalog response does not contain %q", want)
		}
	}
	for _, absent := range []string{`&laquo;`, `&raquo;`, `/static/pagination.js`} {
		if strings.Contains(body, absent) {
			t.Fatalf("catalog response unexpectedly contains pagination markup %q", absent)
		}
	}
}

func TestAuthorSeriesAndTagPagesRenderPerPage(t *testing.T) {
	w, _ := newUploadTestInterface(t)
	w.rootPath = ".."

	if _, err := w.db.Exec(`
		CREATE TABLE tags (id INTEGER PRIMARY KEY, name TEXT);
		CREATE TABLE book_tags (book_id INTEGER, tag_id INTEGER);
		INSERT INTO authors (id, full_name, full_name_lower, last_name_lower)
			VALUES (1, 'Author', 'author', 'author');
		INSERT INTO tags (id, name) VALUES (1, 'Tag');
	`); err != nil {
		t.Fatal(err)
	}

	for i := 1; i <= 5; i++ {
		if _, err := w.db.Exec(`
			INSERT INTO books (title, title_lower, series, series_lower, series_number, file_type, file_hash)
			VALUES (?, ?, 'Series', 'series', ?, 'fb2', ?)
		`, fmt.Sprintf("Book %d", i), fmt.Sprintf("book %d", i), fmt.Sprintf("%d", i), fmt.Sprintf("hash%d", i)); err != nil {
			t.Fatal(err)
		}
		if _, err := w.db.Exec(`INSERT INTO book_authors (book_id, author_id) VALUES (?, 1)`, i); err != nil {
			t.Fatal(err)
		}
		if _, err := w.db.Exec(`INSERT INTO book_tags (book_id, tag_id) VALUES (?, 1)`, i); err != nil {
			t.Fatal(err)
		}
	}

	tests := []struct {
		name    string
		target  string
		handler http.HandlerFunc
	}{
		{name: "author", target: "/author/1?per_page=2", handler: w.ShowAuthorHandler},
		{name: "series", target: "/s/Series?per_page=2", handler: w.ShowSeriesHandler},
		{name: "tag", target: "/tag/Tag?per_page=2", handler: w.ShowTagHandler},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			rec := httptest.NewRecorder()
			req := httptest.NewRequest(http.MethodGet, tt.target, nil)
			tt.handler(rec, req)

			if rec.Code != http.StatusOK {
				t.Fatalf("status = %d, want %d: %s", rec.Code, http.StatusOK, rec.Body.String())
			}

			body := rec.Body.String()
			for _, want := range []string{
				`data-page-total="5"`,
				`data-page-per="2"`,
				`per_page=2`,
				`href="/book/hash`,
			} {
				if !strings.Contains(body, want) {
					t.Fatalf("%s response does not contain %q", tt.name, want)
				}
			}
			for _, absent := range []string{
				`href="/book/1"`,
				`href="/book/2"`,
				`href="/book/3"`,
			} {
				if strings.Contains(body, absent) {
					t.Fatalf("%s response unexpectedly contains numeric book link %q", tt.name, absent)
				}
			}
		})
	}
}

func TestPaginationConfigPerPage(t *testing.T) {
	w, _ := newUploadTestInterface(t)

	w.config.PaginationThreshold = 42
	if got := w.paginationConfigPerPage(); got != 42 {
		t.Fatalf("paginationConfigPerPage() = %d, want 42", got)
	}

	w.config.PaginationThreshold = 0
	if got := w.paginationConfigPerPage(); got != defaultWebPerPage {
		t.Fatalf("paginationConfigPerPage() with zero = %d, want %d", got, defaultWebPerPage)
	}

	w.config = nil
	if got := w.paginationConfigPerPage(); got != defaultWebPerPage {
		t.Fatalf("paginationConfigPerPage() without config = %d, want %d", got, defaultWebPerPage)
	}
}
