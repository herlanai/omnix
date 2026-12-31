package research

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"regexp"
	"sort"
	"strconv"
	"strings"

	"github.com/herlanai/omnix/internal/netx"
)

// Wikipedia searches a host-selected language edition through the MediaWiki
// Action API. The server returns short plain-text extracts and article links.
// Use original articles and their cited references to review material claims.
type Wikipedia struct {
	Language string
	BaseURL  string
	Client   *http.Client
}

var language = regexp.MustCompile(`^[a-z]{2,12}(-[a-z0-9]{1,12})*$`)

// SearchParallelism asks Collect to serialize queries for this provider.
func (Wikipedia) SearchParallelism() int { return 1 }

func (w Wikipedia) Search(ctx context.Context, q string, limit int) ([]Document, error) {
	if err := validate(q, limit); err != nil {
		return nil, err
	}
	lang := strings.ToLower(w.Language)
	if lang == "" {
		lang = "en"
	}
	if !language.MatchString(lang) || len(lang) > 32 {
		return nil, errors.New("research: invalid Wikipedia language")
	}
	base := strings.TrimRight(w.BaseURL, "/")
	if base == "" {
		base = "https://" + lang + ".wikipedia.org"
	}
	params := url.Values{
		"action": {"query"}, "format": {"json"}, "formatversion": {"2"}, "generator": {"search"},
		"gsrsearch": {q}, "gsrnamespace": {"0"}, "gsrlimit": {strconv.Itoa(limit)},
		"prop": {"extracts|info"}, "exintro": {"1"}, "explaintext": {"1"}, "exchars": {"900"}, "exlimit": {strconv.Itoa(limit)}, "inprop": {"url"},
	}
	type page struct {
		Title   string `json:"title"`
		URL     string `json:"fullurl"`
		Extract string `json:"extract"`
		Index   int    `json:"index"`
	}
	var result struct {
		Error *struct{} `json:"error"`
		Query struct {
			Pages []page `json:"pages"`
		} `json:"query"`
		Complete bool `json:"batchcomplete"`
	}
	if err := netx.JSON(ctx, w.Client, "GET", base+"/w/api.php?"+params.Encode(), nil, nil, 1<<20, &result); err != nil {
		return nil, err
	}
	if result.Error != nil || result.Query.Pages == nil && !result.Complete {
		return nil, errors.New("research: Wikipedia query rejected or unavailable")
	}
	pages := result.Query.Pages
	sort.SliceStable(pages, func(i, j int) bool { return pages[i].Index < pages[j].Index })
	var out []Document
	for _, v := range pages[:min(len(pages), limit)] {
		out = append(out, Document{Title: v.Title, URL: v.URL, Excerpt: v.Extract})
	}
	return out, nil
}
