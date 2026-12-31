// Package mcp bridges host-selected Model Context Protocol tools into OmniX.
// This package is optional. The core agent does not import the protocol SDK.
package mcp

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/google/jsonschema-go/jsonschema"
	"github.com/herlanai/omnix"
	"github.com/herlanai/omnix/internal/netx"
	sdk "github.com/modelcontextprotocol/go-sdk/mcp"
)

type Config struct {
	Endpoint string
	Token    string
	Client   *http.Client
}

// Binding admits a single function. Name is the exact server tool name.
// Alias is a provider-compatible local name, defaulting to Name. Description
// can replace a server-supplied description. MaxCalls defaults to one per turn.
type Binding struct {
	Name        string
	Alias       string
	Description string
	MaxCalls    int
}

// Session freezes the catalog at connection time. Close after all agents stop.
type Session struct {
	remote  *sdk.ClientSession
	catalog []omnix.Spec
}

const maxResponse = 4 << 20

var validAlias = regexp.MustCompile(`^[A-Za-z0-9_-]{1,64}$`)

type bounded struct {
	next            http.RoundTripper
	endpoint, token string
}
type body struct {
	io.Reader
	io.Closer
}

func (b bounded) RoundTrip(r *http.Request) (*http.Response, error) {
	if r.URL.String() != b.endpoint {
		return nil, errors.New("mcp: unexpected destination")
	}
	req := r.Clone(r.Context())
	if b.token != "" {
		req.Header.Set("Authorization", "Bearer "+b.token)
	}
	resp, err := b.next.RoundTrip(req)
	if err != nil {
		return nil, err
	}
	if resp.ContentLength > maxResponse {
		resp.Body.Close()
		return nil, errors.New("mcp: response exceeds 4 MiB")
	}
	resp.Body = body{io.LimitReader(resp.Body, maxResponse), resp.Body}
	return resp, nil
}

// Connect uses Streamable HTTP and the 2025-11-25 initialization handshake.
// Only the configured host is contacted. Redirects, standalone streams,
// sampling, user elicitation and automatic transport retries are disabled.
// Use a server you trust. Descriptions and results may reach the model.
func Connect(ctx context.Context, c Config) (*Session, error) {
	u, err := netx.Endpoint(c.Endpoint)
	if err != nil {
		return nil, err
	}
	hc := http.Client{Timeout: 90 * time.Second}
	if c.Client != nil {
		hc = *c.Client
	}
	if hc.Transport == nil {
		hc.Transport = http.DefaultTransport
	}
	hc.Jar = nil
	hc.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	hc.Transport = bounded{hc.Transport, u.String(), c.Token}
	transport := &sdk.StreamableClientTransport{Endpoint: u.String(), HTTPClient: &hc, MaxRetries: -1, DisableStandaloneSSE: true, MaxEventSize: maxResponse}
	client := sdk.NewClient(&sdk.Implementation{Name: "omnix", Version: "2"}, &sdk.ClientOptions{Logger: slog.New(slog.DiscardHandler), Capabilities: &sdk.ClientCapabilities{}})
	remote, err := client.Connect(ctx, transport, &sdk.ClientSessionOptions{ProtocolVersion: "2025-11-25"})
	if err != nil {
		return nil, connectionError(ctx, "initialize")
	}
	s := &Session{remote: remote}
	if err = s.discover(ctx); err != nil {
		remote.Close()
		return nil, err
	}
	return s, nil
}

func connectionError(ctx context.Context, action string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	return fmt.Errorf("mcp: %s failed, verify the endpoint and authorization", action)
}

func (s *Session) discover(ctx context.Context) error {
	names, cursors := map[string]bool{}, map[string]bool{}
	params := &sdk.ListToolsParams{}
	total := 0
	for range 32 {
		page, err := s.remote.ListTools(ctx, params)
		if err != nil {
			return connectionError(ctx, "discovery")
		}
		for _, tool := range page.Tools {
			if tool == nil || strings.TrimSpace(tool.Name) == "" || names[tool.Name] || len(tool.Name) > 256 {
				return errors.New("mcp: invalid or duplicate remote tool")
			}
			raw, err := json.Marshal(tool.InputSchema)
			total += len(raw) + len(tool.Description)
			if err != nil || len(s.catalog) >= 1024 || total > maxResponse {
				return errors.New("mcp: invalid or oversized catalog")
			}
			names[tool.Name] = true
			s.catalog = append(s.catalog, omnix.Spec{Name: tool.Name, Description: tool.Description, Parameters: raw})
		}
		if page.NextCursor == "" {
			return nil
		}
		if cursors[page.NextCursor] {
			return errors.New("mcp: repeated pagination cursor")
		}
		cursors[page.NextCursor] = true
		params.Cursor = page.NextCursor
	}
	return errors.New("mcp: too many tool pages")
}

func (s *Session) Close() error { return s.remote.Close() }

// Catalog lists remote capabilities without granting any of them.
func (s *Session) Catalog() []omnix.Spec {
	out := slices.Clone(s.catalog)
	for i := range out {
		out[i].Parameters = slices.Clone(out[i].Parameters)
	}
	return out
}

func (s *Session) Tools(selected ...Binding) ([]omnix.Tool, error) {
	var tools []omnix.Tool
	aliases, used := map[string]bool{}, map[string]bool{}
	for _, b := range selected {
		if b.Alias == "" {
			b.Alias = b.Name
		}
		if !validAlias.MatchString(b.Alias) || aliases[b.Alias] || used[b.Name] || b.MaxCalls < 0 {
			return nil, fmt.Errorf("mcp: invalid or duplicate binding %q", b.Alias)
		}
		if b.MaxCalls == 0 {
			b.MaxCalls = 1
		}
		i := slices.IndexFunc(s.catalog, func(v omnix.Spec) bool { return v.Name == b.Name })
		if i < 0 {
			return nil, fmt.Errorf("mcp: no tool %q", b.Name)
		}
		spec := s.catalog[i]
		spec.Name = b.Alias
		if b.Description != "" {
			spec.Description = b.Description
		}
		if len(spec.Parameters) > 64<<10 || len(spec.Description) > 4096 {
			return nil, fmt.Errorf("mcp: %s exceeds tool definition limit", b.Name)
		}
		var schema jsonschema.Schema
		if err := json.Unmarshal(spec.Parameters, &schema); err != nil || schema.Type != "object" {
			return nil, fmt.Errorf("mcp: %s needs an object schema", b.Name)
		}
		resolved, err := schema.Resolve(nil)
		if err != nil {
			return nil, fmt.Errorf("mcp: cannot resolve local schema for %s", b.Name)
		}
		validate := func(raw json.RawMessage) error {
			if len(raw) > 256<<10 {
				return errors.New("mcp: request exceeds 256 KiB")
			}
			var value map[string]any
			decoder := json.NewDecoder(bytes.NewReader(raw))
			decoder.UseNumber()
			if decoder.Decode(&value) != nil || resolved.Validate(value) != nil {
				return errors.New("mcp: arguments do not match the tool schema")
			}
			return nil
		}
		run := func(ctx context.Context, raw json.RawMessage) (any, error) {
			result, err := s.remote.CallTool(ctx, &sdk.CallToolParams{Name: b.Name, Arguments: raw})
			if err != nil {
				return nil, fmt.Errorf("%w: check the remote outcome of %s", omnix.ErrUncertain, b.Alias)
			}
			if result.IsError || result.NeedsInput() {
				return nil, errors.New("mcp: remote tool failed or needs additional input")
			}
			if result.StructuredContent != nil {
				return result.StructuredContent, nil
			}
			var texts []string
			for _, part := range result.Content {
				if v, ok := part.(*sdk.TextContent); ok {
					texts = append(texts, v.Text)
				}
			}
			if len(texts) == 0 {
				return nil, errors.New("mcp: expected structured data or text")
			}
			return strings.Join(texts, "\n"), nil
		}
		tools = append(tools, omnix.DefineJSON(spec, validate, run).MaxCalls(b.MaxCalls))
		aliases[b.Alias], used[b.Name] = true, true
	}
	return tools, nil
}
