// web/pagination.go
package web

import (
	"net/http"
	"strconv"
	"strings"
)

const (
	// defaultWebPerPage используется, если в конфигурации нет валидного значения.
	defaultWebPerPage = 60

	// Границы для параметра per_page, который присылает браузер.
	minWebPerPage = 1
	maxWebPerPage = 240
)

// parsePageParams разбирает page и per_page из запроса.
// per_page ограничивается разумными пределами, чтобы запрос нельзя было
// использовать для выгрузки всей библиотеки одним запросом.
func parsePageParams(r *http.Request, configPerPage int) (page, perPage int) {
	page = 1
	if value := strings.TrimSpace(r.URL.Query().Get("page")); value != "" {
		if parsed, err := strconv.Atoi(value); err == nil && parsed > 0 {
			page = parsed
		}
	}

	perPage = configPerPage
	if perPage <= 0 {
		perPage = defaultWebPerPage
	}

	if value := strings.TrimSpace(r.URL.Query().Get("per_page")); value != "" {
		if parsed, err := strconv.Atoi(value); err == nil && parsed > 0 {
			perPage = parsed
		}
	}

	if perPage < minWebPerPage {
		perPage = minWebPerPage
	}
	if perPage > maxWebPerPage {
		perPage = maxWebPerPage
	}

	return page, perPage
}

// parseCatalogRange разбирает диапазон книг для каталога.
// Обычная страница использует page/per_page, а кнопка «Ещё» запрашивает
// фрагмент (format=fragment) с явными offset/limit, чтобы добавить книги
// к уже показанным, не перезагружая страницу.
func parseCatalogRange(r *http.Request, page, perPage int) (offset, limit int, fragment bool) {
	format := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("format")))
	fragment = format == "fragment" || format == "cards"
	if !fragment {
		return (page - 1) * perPage, perPage, false
	}

	offset = 0
	if value := strings.TrimSpace(r.URL.Query().Get("offset")); value != "" {
		if parsed, err := strconv.Atoi(value); err == nil && parsed >= 0 {
			offset = parsed
		}
	}

	limit = perPage
	if value := strings.TrimSpace(r.URL.Query().Get("limit")); value != "" {
		if parsed, err := strconv.Atoi(value); err == nil && parsed > 0 {
			limit = parsed
		}
	}
	if limit < minWebPerPage {
		limit = minWebPerPage
	}
	if limit > maxWebPerPage {
		limit = maxWebPerPage
	}

	return offset, limit, true
}

// clampPage не даёт запросить страницу за пределами выборки после изменения
// per_page: браузер присылает новое количество книг, а номер страницы мог
// остаться прежним.
func clampPage(page, perPage, total int) (int, int) {
	if total <= 0 {
		return 1, 0
	}
	if perPage <= 0 {
		perPage = defaultWebPerPage
	}

	totalPages := (total + perPage - 1) / perPage
	if totalPages < 1 {
		totalPages = 1
	}
	if page < 1 {
		page = 1
	}
	if page > totalPages {
		page = totalPages
	}

	return page, (page - 1) * perPage
}

// paginationConfigPerPage возвращает значение пагинации из конфигурации.
func (w *WebInterface) paginationConfigPerPage() int {
	if w.config != nil && w.config.PaginationThreshold > 0 {
		return w.config.PaginationThreshold
	}
	return defaultWebPerPage
}
