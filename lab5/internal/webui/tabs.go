package webui

import (
	"fmt"
	"net/http"
	"sync"
	"time"
)

// Соединение живёт вместе с вкладкой. Пауза позволяет обновить страницу.
func WithTabLifetime(next http.Handler, shutdown func()) http.Handler {
	var mu sync.Mutex
	tabs, generation := 0, 0
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/tab" {
			next.ServeHTTP(w, r)
			return
		}
		if r.Method != "GET" || r.Header.Get("Accept") != "text/event-stream" || r.Header.Get("Sec-Fetch-Site") == "cross-site" {
			http.Error(w, "недопустимый запрос", http.StatusForbidden)
			return
		}
		mu.Lock()
		tabs++
		generation++
		mu.Unlock()
		defer func() {
			mu.Lock()
			defer mu.Unlock()
			tabs--
			if tabs == 0 {
				current := generation
				time.AfterFunc(2*time.Second, func() {
					mu.Lock()
					defer mu.Unlock()
					if tabs == 0 && generation == current {
						shutdown()
					}
				})
			}
		}()
		w.Header().Set("Content-Type", "text/event-stream")
		w.Header().Set("Cache-Control", "no-store")
		rc := http.NewResponseController(w)
		ticker := time.NewTicker(5 * time.Second)
		defer ticker.Stop()
		for {
			if err := rc.SetWriteDeadline(time.Now().Add(3 * time.Second)); err != nil {
				return
			}
			if _, err := fmt.Fprint(w, "retry: 300\n: вкладка открыта\n\n"); err != nil {
				return
			}
			if rc.Flush() != nil {
				return
			}
			select {
			case <-r.Context().Done():
				return
			case <-ticker.C:
			}
		}
	})
}
