package webui

import (
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func TestLastTabDisconnect(t *testing.T) {
	stopped := make(chan struct{})
	server := httptest.NewServer(WithTabLifetime(http.NotFoundHandler(), func() { close(stopped) }))
	defer server.Close()
	open := func() *http.Response {
		req, _ := http.NewRequest("GET", server.URL+"/api/tab", nil)
		req.Header.Set("Accept", "text/event-stream")
		r, err := server.Client().Do(req)
		if err != nil {
			t.Fatal(err)
		}
		if r.StatusCode != 200 {
			r.Body.Close()
			t.Fatal(r.Status)
		}
		return r
	}
	a := open()
	a.Body.Close()
	b := open()
	select {
	case <-stopped:
		t.Fatal("обновление страницы завершило процесс")
	case <-time.After(2200 * time.Millisecond):
	}
	b.Body.Close()
	select {
	case <-stopped:
	case <-time.After(3 * time.Second):
		t.Fatal("закрытие вкладки не обнаружено")
	}
}
