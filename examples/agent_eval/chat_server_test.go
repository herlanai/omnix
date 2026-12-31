package main

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
	"testing/fstest"
)

func TestChatLocalOnly(t *testing.T) {
	client := fstest.MapFS{
		"index.html":        {Data: []byte("<main>test</main>")},
		"assets/app.js":     {Data: []byte("app()")},
		"config.local.json": {Data: []byte("private")},
	}
	handler := chatHandler(client, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	}), 7820)
	const base = "http://127.0.0.1:7820"
	for _, tc := range []struct {
		method, url, origin, header string
		status                      int
	}{
		{"GET", base + "/", "", "", 200},
		{"GET", base + "/assets/app.js", "", "", 200},
		{"GET", base + "/assets/", "", "", 404},
		{"GET", base + "/config.local.json", "", "", 404},
		{"GET", base + "/assets/..%2Fconfig.local.json", "", "", 404},
		{"GET", "http://other.invalid:7820/api/config", "", "", 403},
		{"GET", base + "/api/config", "http://other.invalid", "", 403},
		{"POST", base + "/api/chat", "", "", 403},
		{"POST", base + "/api/chat", "http://other.invalid", "chat", 403},
		{"POST", base + "/api/chat", base, "chat", 204},
	} {
		req := httptest.NewRequest(tc.method, tc.url, nil)
		req.Header.Set("Origin", tc.origin)
		req.Header.Set("X-OmniX", tc.header)
		req.Header.Set("Content-Type", "application/json; charset=utf-8")
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, req)
		if w.Code != tc.status || w.Header().Get("Access-Control-Allow-Origin") != "" {
			t.Errorf("%s %s origin %q: got %d, want %d", tc.method, tc.url, tc.origin, w.Code, tc.status)
		}
	}
}

func TestChatFlags(t *testing.T) {
	for _, flag := range []string{"-live", "-list", "-port=0", "-port=65536", "-instructions=unused"} {
		if runCLI(context.Background(), []string{"-chat", flag}, io.Discard) != 2 {
			t.Errorf("accepted %s", flag)
		}
	}
}
