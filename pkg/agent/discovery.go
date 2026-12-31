package agent

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode"

	"github.com/herlanai/omnix/pkg/brand"
	"github.com/herlanai/omnix/pkg/tools"
)

// SearchToolsName is the temporary discovery tool. Explicit allowlists must
// permit both this name and the tools the agent should be able to discover.
const SearchToolsName = "search_tools"

// Each discovery belongs to one run. Nothing is registered on the pipeline,
// which may simultaneously serve other agents with different permissions.
type discovery struct {
	pipeline *tools.Pipeline
	pending  map[string]map[string]int
	search   *tools.Tool
	issued   map[brand.ToolCallID][]string
}

func newDiscovery(p *tools.Pipeline, deferred []string) (*discovery, error) {
	if len(deferred) == 0 {
		return nil, nil
	}
	if p == nil || p.Lookup(SearchToolsName) != nil {
		return nil, errors.New("agent: tool discovery requires a pipeline without a registered search_tools")
	}
	d := &discovery{pipeline: p, pending: make(map[string]map[string]int, len(deferred))}
	for _, name := range deferred {
		t := p.Lookup(name)
		if t == nil || strings.TrimSpace(name) == "" {
			return nil, fmt.Errorf("agent: unregistered deferred tool %q", name)
		}
		d.pending[name] = discoveryIndex(t)
	}
	return d, nil
}

// The caller's scope limits *both* the search corpus and the visible tools.
// The latter is immutable until the next step, even within a batch of calls.
func (d *discovery) step(ctx context.Context) (context.Context, *tools.Tool) {
	if d == nil {
		return ctx, nil
	}
	d.search, d.issued = nil, nil
	visible := []string{}
	var candidates []*tools.Tool
	for _, t := range d.pipeline.Tools() {
		if !tools.ToolAllowed(ctx, t.Name) {
			continue
		}
		if _, hidden := d.pending[t.Name]; hidden {
			candidates = append(candidates, t)
		} else {
			visible = append(visible, t.Name)
		}
	}
	if len(candidates) > 0 && tools.ToolAllowed(ctx, SearchToolsName) {
		visible = append(visible, SearchToolsName)
		d.issued = make(map[brand.ToolCallID][]string)
		d.search = d.searchTool(candidates, d.issued)
	}
	return tools.WithAllowedTools(ctx, visible), d.search
}

type discoveryMatch struct {
	Name        string `json:"name"`
	Description string `json:"description"`
	score       int
}

type discoveryResult struct {
	Matches  []discoveryMatch `json:"matches"`
	NextStep string           `json:"next_step"`
}

func (d *discovery) searchTool(candidates []*tools.Tool, issued map[brand.ToolCallID][]string) *tools.Tool {
	return &tools.Tool{
		Name: SearchToolsName,
		Description: "Find additional tools by exact name or keywords from their names, descriptions and parameters. " +
			"Use matching tools on the next step, not in the same batch. Search alone does not perform the task.",
		Schema: &tools.JsonSchemaNode{
			Type: tools.TypeObject, Required: []string{"query"}, AdditionalProperties: new(false),
			Properties: map[string]*tools.JsonSchemaNode{
				"query": {Type: tools.TypeString, MinLength: new(1), MaxLength: new(200)},
				"limit": {Type: tools.TypeInteger, Minimum: new(1.0), Maximum: new(5.0), Default: 3},
			},
		},
		// Serial execution lets each successful call record its own issued
		// names without sharing mutable state with parallel-safe tools.
		Execute: func(ctx context.Context, args map[string]any) (any, error) {
			raw, _ := args["query"].(string)
			query := strings.TrimSpace(raw)
			if query == "" {
				return nil, errors.New("search_tools: provide a tool name or keywords")
			}
			limit := 3
			if v, ok := args["limit"]; ok {
				n, err := strconv.Atoi(fmt.Sprint(v))
				if err != nil || n < 1 || n > 5 {
					return nil, errors.New("search_tools: limit must be an integer from 1 to 5")
				}
				limit = n
			}
			keys := discoveryWords(query)
			matches := []discoveryMatch{}
			for _, t := range candidates {
				if err := ctx.Err(); err != nil {
					return nil, err
				}
				exact := strings.EqualFold(query, t.Name)
				score := 0
				for key := range keys {
					score += d.pending[t.Name][key]
				}
				if exact || score > 0 {
					desc := []rune(t.Description)
					match := discoveryMatch{t.Name, string(desc[:min(len(desc), 160)]), score}
					if exact {
						matches = []discoveryMatch{match}
						break
					}
					matches = append(matches, match)
				}
			}
			slices.SortFunc(matches, func(a, b discoveryMatch) int {
				return cmp.Or(cmp.Compare(b.score, a.score), cmp.Compare(a.Name, b.Name))
			})
			matches = matches[:min(limit, len(matches))]
			if len(matches) == 0 {
				return discoveryResult{matches, "No matches. Try different keywords or use an available tool."}, nil
			}
			if ec, ok := tools.ExecContextFrom(ctx); ok && ec.Request != nil {
				id := ec.Request.CallID
				for _, match := range matches {
					issued[id] = append(issued[id], match.Name)
				}
			}
			return discoveryResult{matches, "Use the matching tool on the next step if available."}, nil
		},
	}
}

// Commit only names that reached the final successful result and were
// actually returned by this search. A post-hook may redact or deny results.
func (d *discovery) observe(batch []invocation) {
	if d == nil || d.search == nil {
		return
	}
	for _, c := range batch {
		if c.tool != d.search || c.data.Tool != SearchToolsName || c.result.IsError {
			continue
		}
		var result discoveryResult
		if json.Unmarshal([]byte(c.result.Output), &result) != nil {
			continue
		}
		for _, match := range result.Matches {
			if slices.Contains(d.issued[c.data.CallID], match.Name) {
				delete(d.pending, match.Name)
			}
		}
	}
	d.search, d.issued = nil, nil
}

func discoveryIndex(t *tools.Tool) map[string]int {
	index := map[string]int{}
	add := func(text string, weight int) {
		for key := range discoveryWords(text) {
			index[key] = max(index[key], weight)
		}
	}
	add(t.Name, 5)
	add(t.Description, 1)
	seen := map[*tools.JsonSchemaNode]bool{}
	var visit func(*tools.JsonSchemaNode)
	visit = func(n *tools.JsonSchemaNode) {
		if n == nil || seen[n] {
			return
		}
		seen[n] = true
		add(n.Description, 1)
		for name, child := range n.Properties {
			add(name, 3)
			visit(child)
		}
		visit(n.Items)
		for _, variant := range n.OneOf {
			visit(variant)
		}
	}
	visit(t.Schema)
	return index
}

var discoveryWord = regexp.MustCompile(`\p{Han}+|[[:alnum:]]+`)

// Index snake_case and camelCase words as well as adjacent Han pairs. The
// set avoids letting repeated keywords or descriptions distort relevance.
func discoveryWords(text string) map[string]bool {
	words := map[string]bool{}
	for _, word := range discoveryWord.FindAllString(text, -1) {
		runes := []rune(word)
		if len(runes) > 1 && unicode.Is(unicode.Han, runes[0]) {
			for i := 1; i < len(runes); i++ {
				words[string(runes[i-1:i+1])] = true
			}
			continue
		}
		words[strings.ToLower(word)] = true
		start := 0
		for i := 1; i < len(runes); i++ {
			if unicode.IsLower(runes[i-1]) && unicode.IsUpper(runes[i]) {
				words[strings.ToLower(word[start:i])] = true
				start = i
			}
		}
		if start > 0 {
			words[strings.ToLower(word[start:])] = true
		}
	}
	return words
}
