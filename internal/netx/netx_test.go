package netx

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestEndpointPolicy(t *testing.T) {
	for _, raw := range []string{"https://example.org/api?x=y", "http://localhost:8080", "http://127.0.0.1", "http://[::1]:9090/v1"} {
		if _, err := Endpoint(raw); err != nil {
			t.Errorf("%s %v", raw, err)
		}
	}
	for _, raw := range []string{"", "/path", "https://", "file:///tmp/test", "http://localhost.site", "https://user:pass@example.org", "http://192.0.2.12", "https://example.org/#private"} {
		if _, err := Endpoint(raw); err == nil {
			t.Errorf("accepted %s", raw)
		}
	}
}

func TestSecretAndRedirectBoundary(t *testing.T) {
	var followed atomic.Bool
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/elsewhere" {
			followed.Store(true)
			return
		}
		if r.Header.Get("Authorization") != "Bearer example" || r.Header.Get("Content-Type") != "application/json" || r.Header.Get("Accept") != "application/json" || r.Method != http.MethodPost {
			t.Error("request headers", r.Header)
		}
		body, err := io.ReadAll(r.Body)
		if err != nil || string(body) != `{"query":"prompt"}` {
			t.Error(string(body), err)
		}
		switch r.URL.Path {
		case "/move":
			http.Redirect(w, r, "/elsewhere", http.StatusTemporaryRedirect)
		case "/full":
			http.Error(w, "sensitive prompt is too long", http.StatusBadRequest)
		case "/busy":
			http.Error(w, "sensitive prompt is too long", http.StatusServiceUnavailable)
		default:
			_, _ = io.WriteString(w, `{"n":12}`)
		}
	}))
	defer server.Close()
	client := server.Client()
	cred := Bearer("example")
	if Bearer("").Get("Authorization") != "" {
		t.Fatal("set empty token")
	}
	for _, tc := range []struct {
		path string
		code int
		full bool
	}{{"/move", 307, false}, {"/full", 400, true}, {"/busy", 503, false}, {"/ok", 0, false}} {
		var out struct{ N int }
		err := JSON(t.Context(), client, http.MethodPost, server.URL+tc.path+"?signature=sensitive", cred, map[string]string{"query": "prompt"}, 8, &out)
		if tc.code == 0 {
			if err != nil || out.N != 12 {
				t.Fatal(out, err)
			}
			continue
		}
		var status *StatusError
		if !errors.As(err, &status) || status.Code != tc.code || status.Overflow != tc.full || strings.Contains(err.Error(), "sensitive") {
			t.Error(tc, err)
		}
	}
	if followed.Load() || client.CheckRedirect != nil || len(cred) != 1 {
		t.Fatal("redirect followed or caller state changed")
	}
}

func TestBoundedDecodeAndCancel(t *testing.T) {
	for _, tc := range []struct {
		s  string
		n  int64
		ok bool
	}{{"{}", 2, true}, {"{} ", 2, false}, {"{}{}", 8, false}, {`{"secret":`, 128, false}} {
		var value any
		err := Decode(strings.NewReader(tc.s), tc.n, &value)
		if (err == nil) != tc.ok || err != nil && strings.Contains(err.Error(), "secret") {
			t.Errorf("%q %v", tc.s, err)
		}
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { <-r.Context().Done() }))
	defer server.Close()
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := Open(ctx, nil, http.MethodGet, server.URL, nil, nil); !errors.Is(err, context.Canceled) {
		t.Error(err)
	}
	if _, err := Open(t.Context(), &http.Client{Timeout: 30 * time.Millisecond}, http.MethodGet, server.URL, nil, nil); !errors.Is(err, context.DeadlineExceeded) {
		t.Error(err)
	}
	if _, err := Open(t.Context(), nil, http.MethodPost, server.URL, nil, make(chan int)); err == nil {
		t.Error("accepted unsupported JSON")
	}
}
