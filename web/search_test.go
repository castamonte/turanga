package web

import "testing"

func TestParseCatalogSearch(t *testing.T) {
	tests := []struct {
		query     string
		wantText  string
		wantAdult bool
	}{
		{query: "фантастика", wantText: "фантастика", wantAdult: false},
		{query: "18+", wantText: "", wantAdult: true},
		{query: "18+ фантастика", wantText: "фантастика", wantAdult: true},
		{query: "  фантастика   18+  ", wantText: "фантастика", wantAdult: true},
		{query: "2018+", wantText: "2018+", wantAdult: false},
	}

	for _, tt := range tests {
		text, adult := ParseCatalogSearch(tt.query)
		if text != tt.wantText || adult != tt.wantAdult {
			t.Fatalf("ParseCatalogSearch(%q) = (%q, %t), want (%q, %t)", tt.query, text, adult, tt.wantText, tt.wantAdult)
		}
	}
}
