package research

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"github.com/herlanai/omnix/internal/netx"
)

// GitHub searches public repositories without a key. Optional authentication
// is host-owned. Do not attach a token with access to private repositories
// when only public information should be disclosed to the model.
type GitHub struct {
	Token   string
	BaseURL string
	Client  *http.Client
}

func (g GitHub) Search(ctx context.Context, q string, limit int) ([]Document, error) {
	if err := validate(q, limit); err != nil {
		return nil, err
	}
	base := strings.TrimRight(g.BaseURL, "/")
	if base == "" {
		base = "https://api.github.com"
	}
	params := url.Values{"q": {q}, "per_page": {strconv.Itoa(limit)}}
	var out struct {
		Items []struct {
			Name        string `json:"full_name"`
			Link        string `json:"html_url"`
			Description string `json:"description"`
			Private     bool   `json:"private"`
			Updated     string `json:"updated_at"`
		} `json:"items"`
	}
	if err := netx.JSON(ctx, g.Client, "GET", base+"/search/repositories?"+params.Encode(), netx.Bearer(g.Token), nil, 2<<20, &out); err != nil {
		return nil, err
	}
	if out.Items == nil {
		return nil, errors.New("research: GitHub response missing items")
	}
	var docs []Document
	for _, v := range out.Items {
		if v.Private {
			continue
		}
		docs = append(docs, Document{Title: v.Name, URL: v.Link, Excerpt: v.Description, Date: v.Updated})
		if len(docs) == limit {
			break
		}
	}
	return docs, nil
}

// DeepSeek uses the hosted search and fetch endpoints. Search terms and
// selected URLs are sent to the provider. No page URL is opened locally.
type DeepSeek struct {
	APIKey  string
	BaseURL string
	Client  *http.Client
}

func (d DeepSeek) post(ctx context.Context, action string, input, output any) error {
	if strings.TrimSpace(d.APIKey) == "" {
		return errors.New("research: missing DeepSeek key")
	}
	base := strings.TrimSuffix(strings.TrimRight(d.BaseURL, "/"), "/v1")
	if base == "" {
		base = "https://api.deepseek.com"
	}
	return netx.JSON(ctx, d.Client, "POST", base+"/v1/tools/"+action, netx.Bearer(d.APIKey), input, 16<<20, output)
}
func (d DeepSeek) Search(ctx context.Context, q string, limit int) ([]Document, error) {
	if err := validate(q, limit); err != nil {
		return nil, err
	}
	var res struct {
		Results []struct {
			Title   string `json:"title"`
			URL     string `json:"url"`
			Summary string `json:"summary"`
			Snippet string `json:"snippet"`
			Date    string `json:"date"`
		} `json:"results"`
	}
	if err := d.post(ctx, "search", map[string]any{"type": "text", "query": q, "count": limit}, &res); err != nil {
		return nil, err
	}
	if res.Results == nil {
		return nil, errors.New("research: search response missing results")
	}
	var docs []Document
	for _, v := range res.Results[:min(limit, len(res.Results))] {
		if v.Summary == "" {
			v.Summary = v.Snippet
		}
		docs = append(docs, Document{Title: v.Title, URL: v.URL, Excerpt: v.Summary, Date: v.Date})
	}
	return docs, nil
}

func (d DeepSeek) Fetch(ctx context.Context, target string) (string, error) {
	if _, err := canonical(target); err != nil {
		return "", err
	}
	var r struct {
		Content string `json:"content"`
	}
	if err := d.post(ctx, "fetch", map[string]string{"url": target}, &r); err != nil {
		return "", err
	}
	return r.Content, nil
}
