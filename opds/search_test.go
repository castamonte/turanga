package opds

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"turanga/config"
	"turanga/web"
)

func TestOPDSSearchAdultMarker(t *testing.T) {
	db := setupOPDSTest(t)
	webInterface := web.NewWebInterface(db, config.GetConfig(), nil, nil, t.TempDir(), "v0.4")

	rec := httptest.NewRecorder()
	OPDSSearchHandler(webInterface)(rec, httptest.NewRequest(http.MethodGet, "/opds-search/18%2B", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("search status = %d: %s", rec.Code, rec.Body.String())
	}

	body := rec.Body.String()
	if !strings.Contains(body, "<title>Секретная</title>") {
		t.Fatalf("adult book not found in OPDS search: %s", body)
	}
	if strings.Contains(body, "<title>Бета</title>") {
		t.Fatalf("ordinary book found in adult OPDS search: %s", body)
	}

	rec = httptest.NewRecorder()
	OPDSSearchHandler(webInterface)(rec, httptest.NewRequest(http.MethodGet, "/opds-search/%D0%91%D0%B5%D1%82%D0%B0", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("ordinary search status = %d: %s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), "<title>Бета</title>") {
		t.Fatalf("ordinary book not found in OPDS search: %s", rec.Body.String())
	}
}
