// web/status.go
package web

import (
	"context"
	"encoding/json"
	"net/http"
	"time"
)

// statusResponse — ответ /status.
type statusResponse struct {
	Status   string `json:"status"`
	Database string `json:"database"`
}

// StatusHandler отдаёт состояние базы данных.
// HTTP 200 означает, что приложение готово; 503 — что БД недоступна.
func (w *WebInterface) StatusHandler(wr http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), 2*time.Second)
	defer cancel()

	resp := statusResponse{
		Status:   "ok",
		Database: "ok",
	}
	code := http.StatusOK

	if w.db == nil {
		resp.Database = "unavailable"
		resp.Status = "error"
		code = http.StatusServiceUnavailable
	} else if err := w.db.PingContext(ctx); err != nil {
		resp.Database = "error"
		resp.Status = "error"
		code = http.StatusServiceUnavailable
	}

	wr.Header().Set("Content-Type", "application/json; charset=utf-8")
	wr.WriteHeader(code)
	json.NewEncoder(wr).Encode(resp)
}
