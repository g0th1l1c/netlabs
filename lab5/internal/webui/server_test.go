package webui

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"snakes/internal/node"
	"strings"
	"testing"
)

type fakeBackend struct {
	view     node.View
	commands []node.Command
	err      error
}

func (f *fakeBackend) Snapshot() node.View { return f.view }
func (f *fakeBackend) Command(ctx context.Context, cmd node.Command) error {
	if _, ok := ctx.Deadline(); !ok {
		return errors.New("command has no deadline")
	}
	f.commands = append(f.commands, cmd)
	return f.err
}

func TestStateAndEmbeddedPage(t *testing.T) {
	backend := &fakeBackend{view: node.View{Endpoint: "127.0.0.1:9194"}}
	handler := Handler(backend)
	response := httptest.NewRecorder()
	handler.ServeHTTP(response, httptest.NewRequest("GET", "http://127.0.0.1:8080/api/state", nil))
	var got node.View
	if response.Code != http.StatusOK || json.Unmarshal(response.Body.Bytes(), &got) != nil || got.Endpoint != backend.view.Endpoint {
		t.Fatalf("invalid snapshot response: %d %s", response.Code, response.Body.String())
	}
	if response.Header().Get("Cache-Control") != "no-store" {
		t.Fatal("state must never be cached")
	}
	response = httptest.NewRecorder()
	handler.ServeHTTP(response, httptest.NewRequest("GET", "http://127.0.0.1:8080/", nil))
	if response.Code != http.StatusOK || !strings.Contains(response.Body.String(), "<canvas") || !strings.Contains(response.Body.String(), "Выйти из игры") {
		t.Fatal("embedded page missing")
	}
}

func TestCommandsAreBoundedAndSameOrigin(t *testing.T) {
	cases := []struct {
		name, method, origin, contentType, body string
		wantCode                                int
		wantCall                                bool
	}{
		{"valid", "POST", "http://127.0.0.1:8080", "application/json", `{"action":"steer","direction":4}`, 204, true},
		{"CLI without Origin", "POST", "", "application/json", `{"action":"leave"}`, 204, true},
		{"foreign origin", "POST", "https://attacker.example", "application/json", `{"action":"leave"}`, 403, false},
		{"wrong method", "GET", "", "application/json", `{"action":"leave"}`, 405, false},
		{"form", "POST", "", "application/x-www-form-urlencoded", `action=leave`, 415, false},
		{"malformed", "POST", "", "application/json", `{`, 400, false},
		{"unknown field", "POST", "", "application/json", `{"action":"leave","extra":true}`, 400, false},
		{"two objects", "POST", "", "application/json", `{"action":"leave"}{"action":"create"}`, 400, false},
		{"oversized", "POST", "", "application/json", `{"action":"join","name":"` + strings.Repeat("x", 5000) + `"}`, 400, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			backend := &fakeBackend{}
			req := httptest.NewRequest(tc.method, "http://127.0.0.1:8080/api/command", strings.NewReader(tc.body))
			req.Header.Set("Origin", tc.origin)
			req.Header.Set("Content-Type", tc.contentType)
			response := httptest.NewRecorder()
			Handler(backend).ServeHTTP(response, req)
			if response.Code != tc.wantCode || (len(backend.commands) > 0) != tc.wantCall {
				t.Fatalf("status=%d, calls=%d; want %d, call=%v", response.Code, len(backend.commands), tc.wantCode, tc.wantCall)
			}
		})
	}
}

func TestCommandFailureIsVisible(t *testing.T) {
	backend := &fakeBackend{err: errors.New("нет свободного места")}
	req := httptest.NewRequest("POST", "http://127.0.0.1:8080/api/command", strings.NewReader(`{"action":"status","status":0}`))
	req.Header.Set("Content-Type", "application/json")
	response := httptest.NewRecorder()
	Handler(backend).ServeHTTP(response, req)
	if response.Code != http.StatusBadRequest || !strings.Contains(response.Body.String(), backend.err.Error()) {
		t.Fatalf("error must reach UI: %d %s", response.Code, response.Body.String())
	}
}
