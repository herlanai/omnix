package mcp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/herlanai/omnix"
	sdk "github.com/modelcontextprotocol/go-sdk/mcp"
)

func TestToolBridge(t *testing.T) {
	for _, plain := range []bool{false, true} {
		t.Run(fmt.Sprintf("json=%t", plain), func(t *testing.T) {
			ctx := t.Context()
			var executions atomic.Int32
			var deletes atomic.Int32
			service := sdk.NewServer(&sdk.Implementation{Name: "project", Version: "1.0"}, nil)
			service.AddTool(&sdk.Tool{Name: "tasks.lookup", Description: "look up", InputSchema: json.RawMessage(`{"type":"object","properties":{"id":{"type":"integer","minimum":1}},"required":["id"],"additionalProperties":false}`)}, func(_ context.Context, r *sdk.CallToolRequest) (*sdk.CallToolResult, error) {
				executions.Add(1)
				var v struct {
					ID int `json:"id"`
				}
				if err := json.Unmarshal(r.Params.Arguments, &v); err != nil {
					t.Error(err)
				}
				switch v.ID {
				case 1:
					return &sdk.CallToolResult{Content: []sdk.Content{&sdk.TextContent{Text: "checked"}}}, nil
				case 2:
					return &sdk.CallToolResult{Content: []sdk.Content{&sdk.TextContent{Text: "{}"}}, StructuredContent: map[string]any{"title": "short"}}, nil
				default:
					return &sdk.CallToolResult{IsError: true, Content: []sdk.Content{&sdk.TextContent{Text: "private details"}}}, nil
				}
			})
			service.AddTool(&sdk.Tool{Name: "unsafe", InputSchema: map[string]string{"type": "object"}}, func(context.Context, *sdk.CallToolRequest) (*sdk.CallToolResult, error) {
				t.Error("unselected tool")
				return nil, nil
			})
			handler := sdk.NewStreamableHTTPHandler(func(*http.Request) *sdk.Server { return service }, &sdk.StreamableHTTPOptions{JSONResponse: plain})
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method == "GET" || r.Header.Get("Authorization") != "Bearer test" {
					t.Error("unexpected method or auth", r.Method)
				}
				if r.Method == "DELETE" {
					deletes.Add(1)
				}
				handler.ServeHTTP(w, r)
			}))
			defer server.Close()
			s, err := Connect(ctx, Config{Endpoint: server.URL + "/mcp", Token: "test"})
			if err != nil {
				t.Fatal(err)
			}
			if len(s.Catalog()) != 2 {
				t.Fatal("catalog incomplete")
			}
			s.Catalog()[0].Parameters[0] = '!'
			if tools, err := s.Tools(); err != nil || len(tools) != 0 {
				t.Fatal("unexpected grant")
			}
			for _, bad := range []Binding{{Name: "tasks.lookup"}, {Name: "not_visible"}, {Name: "unsafe", MaxCalls: -1}} {
				if _, err := s.Tools(bad); err == nil {
					t.Fatal(bad)
				}
			}
			tools, err := s.Tools(Binding{Name: "tasks.lookup", Alias: "lookup", Description: "read task", MaxCalls: 4})
			if err != nil || len(tools) != 1 || tools[0].Spec().Name != "lookup" || tools[0].Spec().Description != "read task" {
				t.Fatal(err)
			}
			query := tools[0].Invoke
			for _, bad := range []string{`{}`, `{"id":0}`, `{"id":1.2}`, `{"id":1,"extra":"x"}`, `{"id":0,"id":1}`, `{"id":null}`} {
				if _, err := query(ctx, json.RawMessage(bad)); err == nil {
					t.Fatalf("invalid arguments reached service: %s", bad)
				}
			}
			if executions.Load() != 0 {
				t.Fatal("validation ran remotely")
			}
			if _, err := query(omnix.WithAllowedTools(ctx, []string{}), json.RawMessage(`{"id":1}`)); err == nil {
				t.Fatal("ignored scope")
			}
			if got, err := query(ctx, json.RawMessage(`{"id":1}`)); err != nil || got != "checked" {
				t.Fatal(got, err)
			}
			got, err := query(ctx, json.RawMessage(`{"id":2}`))
			if err != nil || got.(map[string]any)["title"] != "short" {
				t.Fatal(got, err)
			}
			if _, err := query(ctx, json.RawMessage(`{"id":3}`)); err == nil || strings.Contains(err.Error(), "private") || errors.Is(err, omnix.ErrUncertain) {
				t.Fatal(err)
			}
			if executions.Load() != 3 {
				t.Fatal("duplicate requests")
			}
			if err = s.Close(); err != nil || deletes.Load() != 1 {
				t.Fatal(err, deletes.Load())
			}
		})
	}
}

func TestInvalidEndpointAndRedirect(t *testing.T) {
	for _, url := range []string{"http://example.com", "https://key@example.org", "file:///tmp", "localhost"} {
		if _, err := Connect(t.Context(), Config{Endpoint: url}); err == nil {
			t.Error(url)
		}
	}
	dest := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { t.Error("followed redirect") }))
	defer dest.Close()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { http.Redirect(w, r, dest.URL, 307) }))
	defer server.Close()
	if _, err := Connect(t.Context(), Config{Endpoint: server.URL, Token: "private-key"}); err == nil || strings.Contains(err.Error(), "private-key") {
		t.Error(err)
	}
}
