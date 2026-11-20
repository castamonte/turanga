package web

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestCatalogSearchAdultMarker(t *testing.T) {
	w, token, _ := newScenarioWeb(t)

	if _, err := w.db.Exec(`
		INSERT INTO books (title, title_lower, series, series_lower, file_type, file_hash, over18)
		VALUES
			('Взрослая книга', 'взрослая книга', '', '', 'fb2', 'adult1', 1),
			('Взрослая фантастика', 'взрослая фантастика', '', '', 'fb2', 'adult2', 1),
			('Обычная книга', 'обычная книга', '', '', 'fb2', 'common1', 0)
	`); err != nil {
		t.Fatal(err)
	}

	search := func(target string, sessionToken string, viaI2P bool) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodGet, target, nil)
		if sessionToken != "" {
			req = authenticatedRequest(http.MethodGet, target, sessionToken)
		}
		if viaI2P {
			req = req.WithContext(context.WithValue(req.Context(), i2pRequestKey{}, true))
		}
		rec := httptest.NewRecorder()
		w.ShowWebInterface(rec, req, w.config)
		if rec.Code != http.StatusOK {
			t.Fatalf("search %q status = %d: %s", target, rec.Code, rec.Body.String())
		}
		return rec
	}

	check := func(rec *httptest.ResponseRecorder, wantTotal string, want []string, absent []string) {
		body := rec.Body.String()
		if !strings.Contains(body, `data-page-total="`+wantTotal+`"`) {
			t.Fatalf("page total %q not found in response", wantTotal)
		}
		for _, s := range want {
			if !strings.Contains(body, s) {
				t.Fatalf("response missing %q", s)
			}
		}
		for _, s := range absent {
			if strings.Contains(body, s) {
				t.Fatalf("response unexpectedly contains %q", s)
			}
		}
	}

	check(search("/?q=18%2B", token, false), "2",
		[]string{"Взрослая книга", "Взрослая фантастика"}, []string{"Обычная книга"})
	check(search("/?q=18%2B", "", false), "0", nil,
		[]string{"Взрослая книга", "Взрослая фантастика", "Обычная книга"})
	check(search("/?q=18%2B", "", true), "2",
		[]string{"Взрослая книга", "Взрослая фантастика"}, []string{"Обычная книга"})
	check(search("/?q=18%2B+%D1%84%D0%B0%D0%BD%D1%82%D0%B0%D1%81%D1%82%D0%B8%D0%BA%D0%B0", token, false), "1",
		[]string{"Взрослая фантастика"}, []string{"Взрослая книга", "Обычная книга"})
}
