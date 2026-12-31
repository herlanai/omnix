// Package ragflow implements scoped, read-only RAGFlow retrieval for OmniX.
// The host supplies the endpoint, bearer key and allowed datasets. A query
// cannot change the scope, retrieval settings or destination.
package ragflow

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/herlanai/omnix/pkg/knowledge"
)

const (
	// MaxResults also fits RAGFlow's default rerank candidate count.
	MaxResults = 64
	// MaxResponseBytes bounds the decompressed REST response.
	MaxResponseBytes = 4 << 20
)

// Config is copied by New. A nil retrieval parameter keeps the server default.
type Config struct {
	// BaseURL is the server root or its /api/v1 URL. Use HTTPS except on loopback.
	BaseURL string
	APIKey  string `json:"-"`
	// DatasetIDs is required. DocumentIDs further restricts those datasets.
	DatasetIDs  []string
	DocumentIDs []string
	// Both settings accept [0,1], including explicit zero.
	SimilarityThreshold    *float64
	VectorSimilarityWeight *float64
	// Timeout covers the whole request and defaults to 15 seconds.
	Timeout time.Duration
}

// Client may be shared by concurrent agents using the same host policy.
type Client struct {
	endpoint string
	key      string
	policy   retrievalRequest
	timeout  time.Duration
	http     http.Client
}

var _ knowledge.Retriever = (*Client)(nil)

// The model can supply only Question and a bounded PageSize. Exclude compiled
// summaries so each citation must point to a source document in the scope.
type retrievalRequest struct {
	Question               string   `json:"question"`
	Page                   int      `json:"page"`
	PageSize               int      `json:"page_size"`
	DatasetIDs             []string `json:"dataset_ids"`
	DocumentIDs            []string `json:"document_ids,omitempty"`
	SimilarityThreshold    *float64 `json:"similarity_threshold,omitempty"`
	VectorSimilarityWeight *float64 `json:"vector_similarity_weight,omitempty"`
	IncludeCompilation     bool     `json:"include_knowledge_compilation"`
}

// New validates the host configuration without making a network request.
func New(cfg Config) (*Client, error) {
	u, err := url.Parse(strings.TrimSpace(cfg.BaseURL))
	if err != nil || u.Hostname() == "" || u.User != nil || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" {
		return nil, errors.New("ragflow: invalid base URL")
	}
	local := strings.EqualFold(u.Hostname(), "localhost") || net.ParseIP(u.Hostname()).IsLoopback()
	if u.Scheme != "https" && !(u.Scheme == "http" && local) {
		return nil, errors.New("ragflow: HTTPS required outside loopback")
	}
	if !strings.HasSuffix(strings.TrimRight(u.Path, "/"), "/api/v1") {
		u = u.JoinPath("api/v1")
	}
	key := strings.TrimSpace(cfg.APIKey)
	if key == "" || strings.IndexFunc(key, func(r rune) bool { return r < '!' || r > '~' }) >= 0 {
		return nil, errors.New("ragflow: invalid API key")
	}
	if len(cfg.DatasetIDs) == 0 || !validIDs(cfg.DatasetIDs) || !validIDs(cfg.DocumentIDs) {
		return nil, errors.New("ragflow: specify at least one dataset and only nonempty source IDs")
	}
	policy := retrievalRequest{
		Page: 1, DatasetIDs: slices.Clone(cfg.DatasetIDs), DocumentIDs: slices.Clone(cfg.DocumentIDs),
		SimilarityThreshold: cfg.SimilarityThreshold, VectorSimilarityWeight: cfg.VectorSimilarityWeight,
	}
	for _, setting := range []**float64{&policy.SimilarityThreshold, &policy.VectorSimilarityWeight} {
		if v := *setting; v != nil {
			if !(*v >= 0 && *v <= 1) {
				return nil, errors.New("ragflow: similarity parameters must be between 0 and 1")
			}
			*setting = new(*v)
		}
	}
	if cfg.Timeout < 0 {
		return nil, errors.New("ragflow: timeout must be positive")
	}
	if cfg.Timeout == 0 {
		cfg.Timeout = 15 * time.Second
	}
	return &Client{
		endpoint: u.JoinPath("retrieval").String(), key: key, policy: policy, timeout: cfg.Timeout,
		http: http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }},
	}, nil
}

func validIDs(ids []string) bool {
	for _, id := range ids {
		if id == "" || strings.TrimSpace(id) != id || !utf8.ValidString(id) {
			return false
		}
	}
	return true
}

// Search retrieves up to limit chunks in server ranking order. It never
// returns upstream error messages, response bodies or transport error details.
func (c *Client) Search(ctx context.Context, query string, limit int) ([]knowledge.Chunk, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	query = strings.TrimSpace(query)
	if query == "" || !utf8.ValidString(query) || utf8.RuneCountInString(query) > 4096 {
		return nil, errors.New("ragflow: expected a query of 1 to 4096 characters")
	}
	if limit < 1 || limit > MaxResults {
		return nil, fmt.Errorf("ragflow: limit must be between 1 and %d", MaxResults)
	}
	payload := c.policy
	payload.Question, payload.PageSize = query, limit
	body, err := json.Marshal(payload)
	if err != nil {
		return nil, errors.New("ragflow: could not encode retrieval request")
	}
	ctx, cancel := context.WithTimeout(ctx, c.timeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.endpoint, bytes.NewReader(body))
	if err != nil {
		return nil, errors.New("ragflow: invalid retrieval request")
	}
	req.Header.Set("Authorization", "Bearer "+c.key)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")
	resp, err := c.http.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, errors.New("ragflow: retrieval request failed")
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("ragflow: retrieval HTTP status %d", resp.StatusCode)
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, MaxResponseBytes+1))
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	if err != nil || len(data) > MaxResponseBytes {
		return nil, errors.New("ragflow: unreadable or oversized retrieval response")
	}
	return c.decode(data, limit)
}

func (c *Client) decode(data []byte, limit int) ([]knowledge.Chunk, error) {
	var envelope struct {
		Code *int `json:"code"`
		Data struct {
			Chunks json.RawMessage `json:"chunks"`
		} `json:"data"`
	}
	invalid := errors.New("ragflow: invalid retrieval response")
	if !utf8.Valid(data) || json.Unmarshal(data, &envelope) != nil || envelope.Code == nil {
		return nil, invalid
	}
	if *envelope.Code != 0 {
		return nil, fmt.Errorf("ragflow: retrieval API code %d", *envelope.Code)
	}
	// Decode only as many entries as requested, even if a server ignores
	// page_size. The envelope parser already checked the entire JSON syntax.
	dec := json.NewDecoder(bytes.NewReader(envelope.Data.Chunks))
	if tok, err := dec.Token(); err != nil || tok != json.Delim('[') {
		return nil, invalid
	}
	out := make([]knowledge.Chunk, 0, limit)
	for len(out) < limit && dec.More() {
		var row struct {
			ID         string   `json:"id"`
			DatasetID  string   `json:"dataset_id"`
			DocumentID string   `json:"document_id"`
			Title      string   `json:"document_keyword"`
			Content    string   `json:"content"`
			Score      *float64 `json:"similarity"`
		}
		if dec.Decode(&row) != nil || !validIDs([]string{row.ID, row.DocumentID}) ||
			strings.TrimSpace(row.Content) == "" || row.Score == nil {
			return nil, invalid
		}
		if !slices.Contains(c.policy.DatasetIDs, row.DatasetID) ||
			len(c.policy.DocumentIDs) > 0 && !slices.Contains(c.policy.DocumentIDs, row.DocumentID) {
			return nil, errors.New("ragflow: result outside configured scope")
		}
		if strings.TrimSpace(row.Title) == "" {
			row.Title = row.DocumentID
		}
		out = append(out, knowledge.Chunk{
			ID: row.ID, DatasetID: row.DatasetID, DocumentID: row.DocumentID,
			Title: row.Title, Content: row.Content, Score: *row.Score,
		})
	}
	return out, nil
}
