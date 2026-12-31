package ragflow_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/herlanai/omnix/pkg/knowledge"
	"github.com/herlanai/omnix/pkg/knowledge/ragflow"
)

const (
	testKey = "fixture-bearer-value"
	query   = "测试来源"
	chunk   = `{"id":"c1","dataset_id":"kb","document_id":"doc","document_keyword":"通知.md","content":"文档正文","similarity":0.75}`
)

func config(base string) ragflow.Config {
	return ragflow.Config{BaseURL: base, APIKey: testKey, DatasetIDs: []string{"kb"}, DocumentIDs: []string{"doc"}}
}

func client(t *testing.T, cfg ragflow.Config) *ragflow.Client {
	t.Helper()
	c, err := ragflow.New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func TestRESTContract(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "POST" || r.URL.RequestURI() != "/proxy/api/v1/retrieval" ||
			r.Header.Get("Authorization") != "Bearer "+testKey || r.Header.Get("Content-Type") != "application/json" {
			t.Error("unexpected retrieval request")
		}
		var payload map[string]any
		want := map[string]any{
			"question": query, "page": 1.0, "page_size": 1.0,
			"dataset_ids": []any{"kb"}, "document_ids": []any{"doc"},
			"similarity_threshold": 0.0, "vector_similarity_weight": 0.3,
			"include_knowledge_compilation": false,
		}
		if json.NewDecoder(r.Body).Decode(&payload) != nil || !reflect.DeepEqual(payload, want) {
			t.Errorf("unexpected retrieval parameters: %v", payload)
		}
		// An overfull page cannot exceed the caller's result budget.
		fmt.Fprintf(w, `{"code":0,"data":{"chunks":[%s,%s],"total":2}}`, chunk, chunk)
	}))
	defer srv.Close()
	for _, suffix := range []string{"/proxy/", "/proxy/api/v1/"} {
		cfg := config(srv.URL + suffix)
		cfg.SimilarityThreshold, cfg.VectorSimilarityWeight = new(0.0), new(0.3)
		c := client(t, cfg)
		cfg.DatasetIDs[0], cfg.DocumentIDs[0] = "other", "different"
		*cfg.SimilarityThreshold, *cfg.VectorSimilarityWeight = 1, 1
		got, err := c.Search(t.Context(), query, 1)
		want := []knowledge.Chunk{{
			ID: "c1", DatasetID: "kb", DocumentID: "doc", Title: "通知.md", Content: "文档正文", Score: 0.75,
		}}
		if err != nil || !reflect.DeepEqual(got, want) {
			t.Fatalf("retrieval = %v, %v", got, err)
		}
	}
}

func TestServerDefaultsAndEmptyPage(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var payload map[string]any
		if err := json.NewDecoder(r.Body).Decode(&payload); err != nil {
			t.Error(err)
		}
		for _, name := range []string{"document_ids", "similarity_threshold", "vector_similarity_weight"} {
			if _, ok := payload[name]; ok {
				t.Errorf("unexpected %s", name)
			}
		}
		io.WriteString(w, `{"code":0,"data":{"chunks":[],"total":0}}`)
	}))
	defer srv.Close()
	cfg := config(srv.URL)
	cfg.DocumentIDs = nil
	if got, err := client(t, cfg).Search(t.Context(), query, 5); err != nil || len(got) != 0 {
		t.Fatal(got, err)
	}
}

func TestRejectInvalidConfigAndQueries(t *testing.T) {
	cfg := config("https://example.org")
	for _, update := range []func(*ragflow.Config){
		func(c *ragflow.Config) { c.BaseURL = "http://example.org" },
		func(c *ragflow.Config) { c.BaseURL = "ftp://localhost" },
		func(c *ragflow.Config) { c.BaseURL = "https://user:" + testKey + "@example.org" },
		func(c *ragflow.Config) { c.BaseURL = "https://example.org?token=" + testKey },
		func(c *ragflow.Config) { c.BaseURL = "https://" },
		func(c *ragflow.Config) { c.APIKey = "" },
		func(c *ragflow.Config) { c.APIKey = testKey + "\nX-Test: 1" },
		func(c *ragflow.Config) { c.DatasetIDs = nil },
		func(c *ragflow.Config) { c.DocumentIDs = []string{" "} },
		func(c *ragflow.Config) { c.SimilarityThreshold = new(math.NaN()) },
		func(c *ragflow.Config) { c.VectorSimilarityWeight = new(-0.1) },
		func(c *ragflow.Config) { c.SimilarityThreshold = new(1.1) },
		func(c *ragflow.Config) { c.Timeout = -1 },
	} {
		bad := cfg
		update(&bad)
		if _, err := ragflow.New(bad); err == nil || strings.Contains(err.Error(), testKey) {
			t.Errorf("invalid or unsafe configuration result %v", err)
		}
	}
	srv := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { t.Error("invalid query made a request") }))
	defer srv.Close()
	c := client(t, config(srv.URL))
	for _, v := range []struct {
		q string
		n int
	}{{"", 1}, {" \n", 1}, {"\xff", 1}, {strings.Repeat("爱", 4097), 1}, {query, 0}, {query, ragflow.MaxResults + 1}} {
		if _, err := c.Search(t.Context(), v.q, v.n); err == nil {
			t.Error("accepted invalid input")
		}
	}
}

func TestBadResponsesDiscardEntirePage(t *testing.T) {
	page := func(second string) string { return `{"code":0,"data":{"chunks":[` + chunk + "," + second + `]}}` }
	secret := testKey + query
	for name, body := range map[string]string{
		"api":              `{"code":102,"message":"` + secret + `"}`,
		"not JSON":         secret,
		"no status":        `{"data":{"chunks":[]}}`,
		"no data":          `{"code":0}`,
		"no chunks":        `{"code":0,"data":{"chunks":null}}`,
		"wrong shape":      `{"code":0,"data":{"chunks":{}}}`,
		"no content":       page(strings.Replace(chunk, "文档正文", " ", 1)),
		"missing score":    page(strings.Replace(chunk, "0.75", "null", 1)),
		"missing identity": page(strings.Replace(chunk, "c1", "", 1)),
		"bad dataset":      page(strings.Replace(chunk, `"kb"`, `"other"`, 1)),
		"bad document":     page(strings.Replace(chunk, `"doc"`, `"other"`, 1)),
		"oversize":         strings.Repeat(" ", ragflow.MaxResponseBytes) + page(chunk),
	} {
		t.Run(name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { io.WriteString(w, body) }))
			defer srv.Close()
			results, err := client(t, config(srv.URL)).Search(t.Context(), query, 2)
			if err == nil || len(results) != 0 || strings.Contains(err.Error(), testKey) || strings.Contains(err.Error(), query) || strings.Contains(err.Error(), "文档正文") {
				t.Fatal("expected a sanitized error without partial results")
			}
		})
	}
}

func TestNeverFollowRedirectOrRevealHTTPBody(t *testing.T) {
	var requests atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		if r.URL.Path == "/api/v1/retrieval" {
			w.Header().Set("Location", "/other/"+testKey)
			w.WriteHeader(http.StatusTemporaryRedirect)
		} else {
			w.WriteHeader(http.StatusUnauthorized)
		}
		io.WriteString(w, testKey+query)
	}))
	defer srv.Close()
	for _, path := range []string{"", "/denied"} {
		_, err := client(t, config(srv.URL+path)).Search(t.Context(), query, 1)
		if err == nil || strings.Contains(err.Error(), testKey) || strings.Contains(err.Error(), query) {
			t.Fatal("unsafe HTTP error")
		}
	}
	if requests.Load() != 2 {
		t.Fatal("unexpected redirect or retry")
	}
}

func TestCancellationAndTimeout(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		io.Copy(io.Discard, r.Body)
		w.WriteHeader(http.StatusOK)
		w.(http.Flusher).Flush()
		cancel()
		select {
		case <-r.Context().Done():
		case <-time.After(3 * time.Second):
			t.Error("request not canceled")
		}
	}))
	defer srv.Close()
	cfg := config(srv.URL)
	if _, err := client(t, cfg).Search(ctx, query, 1); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	cfg.Timeout = 50 * time.Millisecond
	if _, err := client(t, cfg).Search(t.Context(), query, 1); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatal(err)
	}
}
