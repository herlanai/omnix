package main

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/herlanai/omnix"
	"github.com/herlanai/omnix/data"
	"github.com/herlanai/omnix/internal/demo"
	"github.com/herlanai/omnix/media"
	"github.com/herlanai/omnix/model"
	"github.com/herlanai/omnix/research"
	"github.com/herlanai/omnix/studio"
	"github.com/herlanai/omnix/workspace"
)

type options struct {
	forceOnRepair                                                       bool
	brief                                                               studio.BriefOptions
	formats, sheet                                                      string
	sheets                                                              map[string]string
	language                                                            string
	review                                                              string
	mcpURL                                                              string
	bindings                                                            []string
	project                                                             string
	write                                                               bool
	command, dir, font, session, search, images, imageModel, videoModel string
	provider, baseURL, model, instructions, allow, require, deliver     string
	fontIndex, retries                                                  int
	events, machine, catalog, video, upload, plain, stream              bool
	tables                                                              []string
	limits                                                              omnix.Limits
	timeout                                                             time.Duration
}

func (o *options) parse(args []string, errOut io.Writer) ([]string, error) {
	o.command = args[0]
	fs := flag.NewFlagSet("omnix "+o.command, flag.ContinueOnError)
	fs.SetOutput(errOut)
	if !admin(o.command) {
		fs.StringVar(&o.dir, "out", "out", "directory for files and references")
		fs.StringVar(&o.font, "font", "", "trusted TTF, OTF or TTC file for local PNG and MP4 labels")
		fs.IntVar(&o.fontIndex, "font-index", 0, "face index in a font collection")
		fs.DurationVar(&o.timeout, "timeout", 10*time.Minute, "deadline per task or direct tool call")
	}
	if o.command != "demo" && o.command != "analyze" && o.command != "call" && o.command != "tools" {
		fs.StringVar(&o.session, "session", "", "private conversation checkpoint file")
	}
	switch o.command {
	case "demo", "analyze", "run", "chat", "resume":
		fs.BoolVar(&o.machine, "json", false, "write result JSON to stdout")
		fs.BoolVar(&o.events, "events", false, "emit event JSON lines to stderr, including draft text")
	}
	switch o.command {
	case "analyze":
		q := &o.brief.Query
		fs.StringVar(&q.Group, "group", "", "grouping column, default all rows")
		fs.StringVar(&q.Op, "op", "count", "count, distinct, sum, mean, min, max, median, p90 or stddev")
		fs.StringVar(&q.Column, "column", "", "measure column for operations other than count")
		fs.StringVar(&q.Order, "order", "desc", "desc, asc, key or input")
		fs.IntVar(&q.Limit, "limit", 0, "groups to include, default 10 with visuals, 1000 otherwise")
		fs.Func("filter", "column,operator,value (repeatable)", func(raw string) error {
			parts := strings.SplitN(raw, ",", 3)
			if len(parts) != 3 || parts[0] == "" || parts[1] == "" {
				return errors.New("expected column,operator,value")
			}
			q.Filters = append(q.Filters, data.Filter{Column: parts[0], Op: parts[1], Value: parts[2]})
			return nil
		})
		fs.StringVar(&o.sheet, "sheet", "", "visible worksheet name in XLSX input")
		fs.StringVar(&o.brief.Title, "title", "", "title for generated visuals")
		fs.StringVar(&o.brief.Language, "lang", "en", "en or zh for generated captions")
		fs.IntVar(&o.brief.Seconds, "seconds", 4, "duration for MP4 in seconds, 1 to 10")
		fs.StringVar(&o.formats, "formats", "xlsx,pptx", "comma-separated xlsx,pptx,png,mp4 or json for analysis alone")
	case "run", "chat", "resume", "call", "tools":
		fs.StringVar(&o.mcpURL, "mcp", "", "trusted MCP Streamable HTTP endpoint, optional OMNIX_MCP_TOKEN")
		fs.Func("mcp-tool", "grant alias=remote_name (repeatable, at most once each per turn)", func(v string) error { o.bindings = append(o.bindings, v); return nil })
		fs.StringVar(&o.project, "workspace", "", "grant read-only access to a clean project directory")
		fs.BoolVar(&o.write, "write", false, "allow creation and exact-match editing inside -workspace")
		fs.BoolVar(&o.catalog, "catalog", false, "include embedded dataset agents (100 projects)")
		fs.Func("sheet", "XLSX dataset name=worksheet, default first visible sheet", func(v string) error {
			key, value, ok := strings.Cut(v, "=")
			if !ok || key == "" || value == "" || o.sheets[key] != "" {
				return errors.New("expected unique dataset name=worksheet")
			}
			if o.sheets == nil {
				o.sheets = map[string]string{}
			}
			o.sheets[key] = value
			return nil
		})
		fs.Func("data", "dataset name=path, repeatable for XLSX, CSV, TSV, JSON or JSONL", func(v string) error { o.tables = append(o.tables, v); return nil })
		fs.StringVar(&o.search, "search", "", "search provider: wikipedia, github, deepseek or catalog (local)")
		fs.StringVar(&o.language, "lang", "en", "Wikipedia language edition, e.g. en or zh")
		fs.StringVar(&o.images, "images", "", "enable paid image generation: openai or ark")
		fs.StringVar(&o.imageModel, "image-model", "", "image model or endpoint ID (defaults to OPENAI_IMAGE_MODEL or ARK_IMAGE_MODEL)")
		fs.BoolVar(&o.video, "video", false, "enable paid Ark video generation and polling")
		fs.StringVar(&o.videoModel, "video-model", os.Getenv("ARK_VIDEO_MODEL"), "Ark video model or endpoint ID")
		fs.BoolVar(&o.upload, "upload-frames", false, "allow sending image artifacts to Ark as video first frames")
		fs.StringVar(&o.allow, "allow", "*", "comma-separated tool allowlist, empty disables tools")
	}
	switch o.command {
	case "run", "chat", "resume":
		fs.StringVar(&o.provider, "provider", env("OMNIX_PROVIDER", "openai"), "openai, responses, deepseek or anthropic")
		fs.StringVar(&o.model, "model", os.Getenv("OMNIX_MODEL"), "model ID, required for agent calls")
		fs.StringVar(&o.baseURL, "base-url", "", "custom API prefix, uses only OMNIX_API_KEY")
		fs.StringVar(&o.instructions, "instructions", "", "trusted UTF-8 instructions file, e.g. SKILL.md")
		fs.BoolVar(&o.plain, "json-model", false, "use non-streaming model JSON")
		fs.BoolVar(&o.stream, "stream", false, "preview draft text on stderr before final verification")
		fs.IntVar(&o.limits.Steps, "steps", 24, "maximum model steps")
		fs.IntVar(&o.limits.Calls, "calls", 48, "maximum tool calls per task")
		fs.IntVar(&o.limits.Parallel, "parallel", 4, "maximum concurrent parallel-safe tools")
		fs.IntVar(&o.limits.Tokens, "tokens", 0, "reported usage cap per task, 0 disables")
		fs.IntVar(&o.limits.OutputTokens, "max-output", 0, "requested model output cap per step, 0 uses provider default")
		fs.IntVar(&o.retries, "retries", 0, "model retries before any visible output")
		if o.command != "resume" {
			fs.BoolVar(&o.forceOnRepair, "force-on-repair", false, "ask a compatible provider to call a sole remaining untried required tool after early completion")
			fs.StringVar(&o.review, "review", "", "tools requiring review before execution, comma separated or *")
			fs.StringVar(&o.require, "require", "", "comma-separated required successful tools")
			fs.StringVar(&o.deliver, "deliver", "", "comma-separated required artifact kinds")
		}
	}
	if err := fs.Parse(args[1:]); err != nil {
		return nil, err
	}
	if o.command == "analyze" {
		o.brief.Formats = names(o.formats)
		if len(o.brief.Formats) == 0 || o.brief.Seconds < 1 || o.brief.Seconds > 10 {
			return nil, errors.New("supply at least one -formats value and -seconds in 1..10")
		}
	}
	if o.forceOnRepair && len(names(o.require)) == 0 {
		return nil, errors.New("-force-on-repair requires -require")
	}
	if o.review != "" && o.session == "" && o.command == "run" {
		return nil, errors.New("-review requires -session for noninteractive runs")
	}
	if o.events && o.stream {
		return nil, errors.New("choose -events or -stream")
	}
	if o.fontIndex < 0 || (o.fontIndex != 0 && o.font == "") {
		return nil, errors.New("invalid -font-index")
	}
	if !admin(o.command) && o.timeout <= 0 {
		return nil, errors.New("expected positive -timeout")
	}
	if o.command == "run" || o.command == "resume" || o.command == "chat" {
		if o.limits.Steps <= 0 || o.limits.Calls <= 0 || o.limits.Parallel <= 0 {
			return nil, errors.New("expected positive -steps, -calls and -parallel (use -allow= to disable all tools)")
		}
	}
	if o.mcpURL == "" && len(o.bindings) > 0 {
		return nil, errors.New("-mcp-tool requires -mcp")
	}
	if o.mcpURL != "" && len(o.bindings) == 0 && o.command != "tools" {
		return nil, errors.New("select tools with -mcp-tool alias=remote_name, inspect with omnix tools -mcp URL")
	}
	if o.write && o.project == "" {
		return nil, errors.New("-write requires -workspace")
	}
	if o.upload && !o.video {
		return nil, errors.New("-upload-frames requires -video")
	}
	switch o.command {
	case "resume", "status", "discard", "reconcile", "uncertain", "reviews", "approve", "deny":
		if o.session == "" {
			return nil, errors.New("-session is required")
		}
	}
	return fs.Args(), nil
}

func env(k, fallback string) string {
	if s := os.Getenv(k); s != "" {
		return s
	}
	return fallback
}

func input(r io.Reader, n int64) ([]byte, error) {
	b, err := io.ReadAll(io.LimitReader(r, n+1))
	if int64(len(b)) > n {
		return nil, fmt.Errorf("input exceeds %d bytes", n)
	}
	return b, err
}

func file(path string, n int64) ([]byte, error) {
	if path == "" {
		return nil, nil
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	return input(f, n)
}

func names(s string) []string {
	list := []string{}
	for _, v := range strings.Split(s, ",") {
		if v = strings.TrimSpace(v); v != "" {
			list = append(list, v)
		}
	}
	return list
}

func (o options) allowed() []string {
	if o.allow == "*" {
		return nil
	}
	return names(o.allow)
}

func (o options) chatModel() (omnix.Model, error) {
	if strings.TrimSpace(o.model) == "" {
		return nil, errors.New("set -model or OMNIX_MODEL")
	}
	var makeModel func(model.Config) omnix.Model
	switch o.provider {
	case "openai":
		makeModel = model.OpenAI
	case "responses":
		makeModel = model.Responses
	case "deepseek":
		makeModel = model.DeepSeek
	case "anthropic":
		makeModel = model.Anthropic
	default:
		return nil, errors.New("unknown -provider")
	}
	key := os.Getenv("OMNIX_API_KEY")
	if o.baseURL == "" {
		k := strings.ToUpper(o.provider) + "_API_KEY"
		if o.provider == "responses" {
			k = "OPENAI_API_KEY"
		}
		key = os.Getenv(k)
		if key == "" {
			return nil, fmt.Errorf("set %s for %s, or use -base-url for your own endpoint", k, o.provider)
		}
	}
	return makeModel(model.Config{APIKey: key, Model: o.model, BaseURL: o.baseURL, JSON: o.plain}), nil
}

func loadTable(path, sheet string) (*data.Table, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	if sheet != "" {
		if !strings.EqualFold(filepath.Ext(path), ".xlsx") {
			return nil, errors.New("-sheet requires an XLSX file")
		}
		return data.ParseXLSX(f, sheet)
	}
	return data.Parse(f, filepath.Ext(path))
}

func (o options) suite(font []byte) (*studio.Studio, error) {
	cfg := studio.Config{Dir: o.dir, Font: font, FontIndex: o.fontIndex, Tables: map[string]*data.Table{}, UploadFrames: o.upload}
	if o.catalog || o.search == "catalog" {
		t, docs, err := demo.Catalog()
		if err != nil {
			return nil, err
		}
		if o.catalog {
			cfg.Tables["agents"] = t
		}
		if o.search == "catalog" {
			cfg.Search = docs
		}
	}
	for _, item := range o.tables {
		name, path, ok := strings.Cut(item, "=")
		if !ok || strings.TrimSpace(name) == "" || path == "" || cfg.Tables[name] != nil {
			return nil, fmt.Errorf("invalid or duplicate -data %q, expected name=path", item)
		}
		t, err := loadTable(path, o.sheets[name])
		if err != nil {
			return nil, fmt.Errorf("dataset %s: %w", name, err)
		}
		cfg.Tables[name] = t
	}
	for name := range o.sheets {
		if cfg.Tables[name] == nil || cfg.Tables[name].Sheet() == "" {
			return nil, fmt.Errorf("no XLSX data supplied for -sheet %q", name)
		}
	}
	switch o.search {
	case "", "catalog":
	case "wikipedia":
		cfg.Search = research.Wikipedia{Language: o.language}
	case "github":
		cfg.Search = research.GitHub{Token: os.Getenv("OMNIX_GITHUB_TOKEN")}
	case "deepseek":
		key := os.Getenv("DEEPSEEK_API_KEY")
		if key == "" && o.command != "tools" {
			return nil, errors.New("set DEEPSEEK_API_KEY to enable web search")
		}
		cfg.Search = research.DeepSeek{APIKey: key}
	default:
		return nil, errors.New("unknown -search provider")
	}
	if o.images != "" {
		if o.images != "openai" && o.images != "ark" {
			return nil, errors.New("unknown -images provider")
		}
		provider := strings.ToUpper(o.images)
		if o.imageModel == "" {
			o.imageModel = os.Getenv(provider + "_IMAGE_MODEL")
		}
		key := os.Getenv(provider + "_API_KEY")
		if (o.imageModel == "" || key == "") && o.command != "tools" {
			return nil, fmt.Errorf("set %s_API_KEY and -image-model to enable images", provider)
		}
		cfg.Images = &media.Images{Provider: o.images, APIKey: key, Model: o.imageModel}
	}
	if o.video {
		key := os.Getenv("ARK_API_KEY")
		if o.command != "tools" && (key == "" || o.videoModel == "" && o.command != "call") {
			return nil, errors.New("set ARK_API_KEY and -video-model to enable video")
		}
		cfg.Video = &media.Video{APIKey: key, Model: o.videoModel}
	}
	return studio.Open(cfg)
}

func (o options) config() (omnix.Config, error) {
	c := omnix.Config{ModelName: o.model, Limits: o.limits, Retries: o.retries}
	c.Limits.Timeout = o.timeout
	m, err := o.chatModel()
	if err != nil {
		return c, err
	}
	c.Model = m
	b, err := file(o.instructions, 256<<10)
	if err != nil {
		return c, err
	}
	if !utf8.Valid(b) {
		return c, errors.New("instructions must be UTF-8")
	}
	c.System = string(b)
	if o.session != "" {
		if err := os.MkdirAll(filepath.Dir(o.session), 0700); err != nil {
			return c, err
		}
		c.Store = omnix.FileStore(o.session)
	}
	return c, nil
}

// resolveExisting canonicalizes existing parents even for a checkpoint file
// that will only be created on the first agent request.
func resolveExisting(name string) (string, error) {
	abs, err := filepath.Abs(name)
	if err != nil {
		return "", err
	}
	var parts []string
	for {
		real, err := filepath.EvalSymlinks(abs)
		if err == nil {
			for i := len(parts) - 1; i >= 0; i-- {
				real = filepath.Join(real, parts[i])
			}
			return real, nil
		}
		if !errors.Is(err, os.ErrNotExist) || abs == filepath.Dir(abs) {
			return "", err
		}
		parts = append(parts, filepath.Base(abs))
		abs = filepath.Dir(abs)
	}
}

func (o options) openProject() (*workspace.Workspace, error) {
	base, err := resolveExisting(o.project)
	if err != nil {
		return nil, err
	}
	opts := workspace.Options{Write: o.write}
	private := []string{o.session, o.dir, o.instructions}
	if o.session != "" {
		private = append(private, o.session+".lock")
	}
	for _, v := range private {
		if v == "" {
			continue
		}
		p, err := resolveExisting(v)
		if err != nil {
			return nil, err
		}
		name, err := filepath.Rel(base, p)
		if err != nil || !filepath.IsLocal(name) {
			continue
		}
		if name == "." {
			return nil, errors.New("workspace and output must be separate directories")
		}
		opts.Exclude = append(opts.Exclude, filepath.ToSlash(name))
	}
	return workspace.Open(base, opts)
}
