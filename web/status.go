// web/status.go
package web

import (
	"context"
	"encoding/json"
	"net/http"
	"time"

	"turanga/nostr"
)

// statusResponse — ответ /status. HTTP 200 означает, что основные компоненты готовы;
// 503 — деградация/недоступность (БД, I2P и т.п.).
type statusResponse struct {
	Status   string          `json:"status"`
	Version  string          `json:"version,omitempty"`
	Database string          `json:"database"`
	I2P      i2pStatusInfo   `json:"i2p"`
	Nostr    nostrStatusInfo `json:"nostr,omitempty"`
}

type i2pStatusInfo struct {
	Status             string `json:"status"`
	Address            string `json:"address,omitempty"`
	Message            string `json:"message,omitempty"`
	StartAttempts      int64  `json:"start_attempts,omitempty"`
	SuccessfulStarts   int64  `json:"successful_starts,omitempty"`
	Restarts           int64  `json:"restarts,omitempty"`
	Failures           int64  `json:"failures,omitempty"`
	LastStartAttemptAt int64  `json:"last_start_attempt_at,omitempty"`
	LastReadyAt        int64  `json:"last_ready_at,omitempty"`
	LastFailureAt      int64  `json:"last_failure_at,omitempty"`
	LastStopAt         int64  `json:"last_stop_at,omitempty"`
	LastError          string `json:"last_error,omitempty"`
}

type nostrRelayStatus struct {
	URL           string `json:"url"`
	Status        string `json:"status"`
	Message       string `json:"message,omitempty"`
	UpdatedAt     int64  `json:"updated_at,omitempty"`
	Connects      int64  `json:"connects,omitempty"`
	Reconnects    int64  `json:"reconnects,omitempty"`
	Errors        int64  `json:"errors,omitempty"`
	LastErrorAt   int64  `json:"last_error_at,omitempty"`
	LastEventAt   int64  `json:"last_event_at,omitempty"`
	LastEventKind int    `json:"last_event_kind,omitempty"`
}

type nostrCleanupStatus struct {
	LastRunAt                int64  `json:"last_run_at,omitempty"`
	LastSuccessAt            int64  `json:"last_success_at,omitempty"`
	LastErrorAt              int64  `json:"last_error_at,omitempty"`
	LastError                string `json:"last_error,omitempty"`
	LastDeletedIncoming      int64  `json:"last_deleted_incoming_requests,omitempty"`
	LastDeletedOldOwn        int64  `json:"last_deleted_old_own_requests,omitempty"`
	LastDeletedRequestBooks  int64  `json:"last_deleted_request_books,omitempty"`
	LastDeletedResponseBooks int64  `json:"last_deleted_response_books,omitempty"`
	LastDeletedReceivedResp  int64  `json:"last_deleted_received_responses,omitempty"`
	TotalRuns                int64  `json:"total_runs,omitempty"`
	TotalErrors              int64  `json:"total_errors,omitempty"`
}

type nostrStatusInfo struct {
	Enabled       bool                `json:"enabled"`
	Status        string              `json:"status,omitempty"`
	Relays        []string            `json:"relays,omitempty"`
	RelayStatuses []nostrRelayStatus  `json:"relay_statuses,omitempty"`
	Connected     int                 `json:"connected_relays,omitempty"`
	Message       string              `json:"message,omitempty"`
	Cleanup       *nostrCleanupStatus `json:"cleanup,omitempty"`
}

// StatusHandler отдаёт состояние базы данных, I2P-туннеля и Nostr.
// HTTP 200 означает, что всё готово; 503 — что приложение работает
// неполноценно (например, I2P-туннель ещё не создан или недоступен).
func (w *WebInterface) StatusHandler(wr http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), 2*time.Second)
	defer cancel()

	resp := statusResponse{
		Status:   "ok",
		Version:  w.appTitle,
		Database: "ok",
		I2P: i2pStatusInfo{
			Status: "unavailable",
		},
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

	if w.i2pClient == nil {
		resp.I2P.Status = "unavailable"
		resp.I2P.Message = "I2P-клиент не инициализирован."
		if code == http.StatusOK {
			resp.Status = "degraded"
			code = http.StatusServiceUnavailable
		}
	} else {
		m := w.i2pClient.GetMetrics()
		resp.I2P = i2pStatusInfo{
			Status:             m.State,
			Address:            m.Address,
			StartAttempts:      m.StartAttempts,
			SuccessfulStarts:   m.SuccessfulStarts,
			Restarts:           m.Restarts,
			Failures:           m.Failures,
			LastStartAttemptAt: m.LastStartAttemptAt,
			LastReadyAt:        m.LastReadyAt,
			LastFailureAt:      m.LastFailureAt,
			LastStopAt:         m.LastStopAt,
			LastError:          m.LastError,
		}

		switch m.State {
		case "ready":
			if resp.I2P.Address == "" {
				if addr, err := w.i2pClient.GetTunnelAddress(); err == nil {
					resp.I2P.Address = addr
				}
			}
			resp.I2P.Message = "I2P-туннель готов."
		case "building":
			resp.I2P.Message = "I2P-туннель строится, идёт подключение к SAM/сети I2P. Это может занять несколько минут."
			if code == http.StatusOK {
				resp.Status = "degraded"
				code = http.StatusServiceUnavailable
			}
		case "error":
			if m.LastError != "" {
				resp.I2P.Message = "Ошибка SAM/I2P: " + m.LastError
			} else {
				resp.I2P.Message = "Ошибка SAM/I2P при создании туннеля."
			}
			if code == http.StatusOK {
				resp.Status = "degraded"
				code = http.StatusServiceUnavailable
			}
		default:
			resp.I2P.Status = "idle"
			if resp.I2P.Status == "" {
				resp.I2P.Status = "idle"
			}
			resp.I2P.Message = "I2P-туннель ещё не готов."
			if code == http.StatusOK {
				resp.Status = "degraded"
				code = http.StatusServiceUnavailable
			}
		}
	}

	// Nostr: индикация конфигурации, доступности релеев и метрик фоновых задач.
	if w.NostrClient == nil {
		resp.Nostr = nostrStatusInfo{
			Enabled: false,
			Status:  "disabled",
			Message: "Nostr-клиент не инициализирован.",
		}
	} else if !w.NostrClient.IsEnabled() {
		cm := w.NostrClient.GetCleanupMetrics()
		resp.Nostr = nostrStatusInfo{
			Enabled: false,
			Status:  "disabled",
			Message: "Nostr отключён или не настроен.",
			Cleanup: mapCleanupMetrics(cm),
		}
	} else {
		ui := w.getNostrUIStatus()
		cm := w.NostrClient.GetCleanupMetrics()
		resp.Nostr = nostrStatusInfo{
			Enabled:   true,
			Status:    "enabled",
			Relays:    ui.Relays,
			Connected: ui.Connected,
			Message:   ui.Message,
			Cleanup:   mapCleanupMetrics(cm),
		}
		for _, st := range ui.RelayStatuses {
			resp.Nostr.RelayStatuses = append(resp.Nostr.RelayStatuses, nostrRelayStatus{
				URL:           st.URL,
				Status:        st.Status,
				Message:       st.Message,
				UpdatedAt:     st.UpdatedAt,
				Connects:      st.Connects,
				Reconnects:    st.Reconnects,
				Errors:        st.Errors,
				LastErrorAt:   st.LastErrorAt,
				LastEventAt:   st.LastEventAt,
				LastEventKind: st.LastEventKind,
			})
		}
		if len(ui.Relays) == 0 {
			resp.Nostr.Status = "no_relays"
		} else if len(ui.RelayStatuses) > 0 && ui.Connected == 0 {
			resp.Nostr.Status = "no_connected_relays"
		}
	}

	wr.Header().Set("Content-Type", "application/json; charset=utf-8")
	wr.WriteHeader(code)
	json.NewEncoder(wr).Encode(resp)
}

func mapCleanupMetrics(cm nostr.CleanupMetrics) *nostrCleanupStatus {
	if cm.TotalRuns == 0 && cm.LastRunAt == 0 && cm.LastSuccessAt == 0 && cm.LastErrorAt == 0 {
		return nil
	}
	return &nostrCleanupStatus{
		LastRunAt:                cm.LastRunAt,
		LastSuccessAt:            cm.LastSuccessAt,
		LastErrorAt:              cm.LastErrorAt,
		LastError:                cm.LastError,
		LastDeletedIncoming:      cm.LastDeletedIncoming,
		LastDeletedOldOwn:        cm.LastDeletedOldOwn,
		LastDeletedRequestBooks:  cm.LastDeletedRequestBooks,
		LastDeletedResponseBooks: cm.LastDeletedResponseBooks,
		LastDeletedReceivedResp:  cm.LastDeletedReceivedResp,
		TotalRuns:                cm.TotalRuns,
		TotalErrors:              cm.TotalErrors,
	}
}
