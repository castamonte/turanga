package web

import "strings"

const adultSearchMarker = "18+"

// ParseCatalogSearch выделяет служебный маркер "18+" из поискового запроса
// и возвращает оставшийся текст. Маркер можно комбинировать с обычным поиском,
// например: "18+ фантастика".
func ParseCatalogSearch(raw string) (string, bool) {
	fields := strings.Fields(raw)
	rest := make([]string, 0, len(fields))
	adultOnly := false
	for _, field := range fields {
		if field == adultSearchMarker {
			adultOnly = true
			continue
		}
		rest = append(rest, field)
	}
	return strings.Join(rest, " "), adultOnly
}
