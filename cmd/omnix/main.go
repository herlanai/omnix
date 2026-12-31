// Command omnix is a single-binary interface to the Go runtime and studio.
package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"path/filepath"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/herlanai/omnix"
	"github.com/herlanai/omnix/data"
	"github.com/herlanai/omnix/internal/demo"
	"github.com/herlanai/omnix/mcp"
	"github.com/herlanai/omnix/studio"
)

const usage = `OmniX • Go agent runtime

  omnix demo [-out out] [-font path]    Build a research pack offline
  omnix analyze [flags] FILE            Turn a table into a workbook, deck, PNG or MP4 offline
  omnix tools [flags]                   Inspect configured tools and JSON schemas
  omnix call [flags] TOOL [JSON|-]      Run a tool directly, without a model
  omnix run [flags] PROMPT|-            Complete a task with a model
  omnix chat [flags]                    Start a conversation
  omnix status -session FILE            Inspect a checkpoint without showing input
  omnix reviews -session FILE           Show exact arguments awaiting review
  omnix uncertain -session FILE         Show calls needing independent verification
  omnix approve -session FILE TICKET    Grant a pending call, without running it
  omnix deny -session FILE TICKET       Reject a pending call, without running it
  omnix resume -session FILE [flags]    Continue a task with the same tools
  omnix reconcile -session FILE JSON|-  Record checked outcomes, never replay calls
  omnix discard -session FILE           Drop an unfinished turn, keeping prior turns

Examples
  omnix demo -out out/research
  omnix analyze -group region -op sum -column revenue sales.xlsx
  omnix tools -mcp https://example.org/mcp   # inspect a trusted server
  omnix call -search github search '{"queries":["agent language:go"]}'
  omnix call -catalog analyze_data '{"table":"agents","query":{"op":"count","group":"license"}}'
  omnix run -provider deepseek -model "$OMNIX_MODEL" -catalog -deliver pptx "按类别介绍这 100 个项目，生成 PPT"
  omnix chat -provider openai -model "$OMNIX_MODEL" -session .omnix/chat.json

Use omnix COMMAND -h for flags. Put flags before prompts and tool names.
Network search, generation, datasets and persistent sessions are opt-in.
`

type terminal struct {
	in       io.Reader
	out, log io.Writer
}

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	err := (terminal{os.Stdin, os.Stdout, os.Stderr}).run(ctx, os.Args[1:])
	stop()
	if err != nil && !errors.Is(err, flag.ErrHelp) {
		os.Exit(1)
	}
}

func safeText(s string) string {
	return strings.Map(func(r rune) rune {
		if r != '\t' && r != '\n' && unicode.IsControl(r) {
			return -1
		}
		return r
	}, s)
}

func (t terminal) json(v any) error {
	enc := json.NewEncoder(t.out)
	enc.SetIndent("", "  ")
	enc.SetEscapeHTML(false)
	return enc.Encode(v)
}

// Keep diagnostics in the same NDJSON stream as runtime events. User input
// (including filenames and multiline model errors) belongs in a JSON string.
func (t terminal) diagnostic(o options, kind, msg string) {
	if o.events {
		_ = json.NewEncoder(t.log).Encode(omnix.Event{Kind: kind, Text: msg, Failed: kind == "cli_error"})
		return
	}
	fmt.Fprintln(t.log, safeText(msg))
}

func (t terminal) show(o options, r omnix.Result, err error) error {
	if o.machine {
		if e := t.json(r); e != nil {
			return errors.Join(err, e)
		}
	} else {
		if r.Answer != "" {
			fmt.Fprintln(t.out, safeText(r.Answer))
		}
		for _, f := range r.Artifacts {
			fmt.Fprintf(t.out, "%-12s %s  (%d bytes)\n", f.Kind, safeText(filepath.Join(o.dir, f.Location)), f.Bytes)
		}
	}
	if errors.Is(err, omnix.ErrReview) {
		if o.command == "chat" {
			t.diagnostic(o, "hint", "Use /reviews to inspect proposed tools.")
		} else {
			t.diagnostic(o, "hint", "Inspect proposed tools with omnix reviews -session "+o.session)
		}
	} else if errors.Is(err, omnix.ErrUncertain) {
		if o.command == "chat" {
			t.diagnostic(o, "hint", "Inspect unresolved calls with /uncertain before reconciling.")
		} else if o.session != "" {
			t.diagnostic(o, "hint", "Inspect unresolved calls with omnix uncertain -session "+o.session)
		}
	} else if err != nil && o.session != "" && r.Steps > 0 {
		t.diagnostic(o, "hint", "Inspect the checkpoint with omnix status -session "+o.session)
	}
	return err
}

func (t terminal) observer(o options) func(omnix.Event) {
	if o.events {
		enc := json.NewEncoder(t.log)
		return func(e omnix.Event) { _ = enc.Encode(e) }
	}
	if !o.stream {
		return nil
	}
	writing := false
	return func(e omnix.Event) {
		if e.Kind == "delta" {
			if !writing {
				fmt.Fprint(t.log, "[draft] ")
			}
			fmt.Fprint(t.log, safeText(e.Text))
			writing = true
		} else if writing {
			fmt.Fprintln(t.log)
			writing = false
		}
		if e.Kind == "tool_start" {
			fmt.Fprintln(t.log, "→", e.Tool)
		}
	}
}

func (t terminal) arg(s string) (string, error) {
	if s != "-" {
		return s, nil
	}
	in, err := input(t.in, 2<<20)
	if err != nil {
		return "", err
	}
	if !utf8.Valid(in) {
		return "", errors.New("stdin must be UTF-8")
	}
	return string(in), nil
}

func admin(command string) bool {
	switch command {
	case "status", "discard", "reconcile", "uncertain", "reviews", "approve", "deny":
		return true
	}
	return false
}

func (t terminal) run(ctx context.Context, args []string) (runErr error) {
	var o options
	defer func() {
		if runErr != nil && !errors.Is(runErr, flag.ErrHelp) {
			t.diagnostic(o, "cli_error", runErr.Error())
		}
	}()
	if len(args) == 0 || slices.Contains([]string{"help", "-h", "--help"}, args[0]) {
		_, err := io.WriteString(t.out, usage)
		return err
	}
	if !admin(args[0]) && !slices.Contains([]string{"run", "chat", "demo", "analyze", "call", "tools", "resume"}, args[0]) {
		return fmt.Errorf("unknown command %q, see omnix help", args[0])
	}
	var help bytes.Buffer
	rest, err := o.parse(args, &help)
	if errors.Is(err, flag.ErrHelp) {
		_, _ = t.log.Write(help.Bytes())
	}
	if err != nil {
		return err
	}
	switch o.command {
	case "run":
		if len(rest) == 0 {
			return errors.New("supply a prompt or - for stdin")
		}
	case "analyze":
		if len(rest) != 1 {
			return errors.New("expected one input table: CSV, TSV, JSON, JSONL or XLSX")
		}
	case "call":
		if len(rest) < 1 || len(rest) > 2 {
			return errors.New("expected TOOL [JSON|-]")
		}
	case "approve", "deny":
		if len(rest) != 1 {
			return errors.New("supply the one-time ticket from omnix reviews")
		}
	case "reconcile":
		if len(rest) != 1 {
			return errors.New("expected JSON array or - for stdin")
		}
	default:
		if len(rest) > 0 {
			return errors.New("unexpected positional arguments, see omnix " + o.command + " -h")
		}
	}
	if admin(o.command) {
		return t.checkpoint(ctx, o, rest)
	}
	font, err := file(o.font, 64<<20)
	if err != nil {
		return err
	}
	if o.command == "demo" || o.command == "call" || o.command == "analyze" {
		var stop context.CancelFunc
		ctx, stop = context.WithTimeout(ctx, o.timeout)
		defer stop()
	}
	if o.command == "demo" {
		r, err := demo.Run(ctx, demo.Options{Dir: o.dir, Font: font, FontIndex: o.fontIndex, Observe: t.observer(o)})
		return t.show(o, r, err)
	}
	if o.command == "analyze" {
		table, err := loadTable(rest[0], o.sheet)
		if err != nil {
			return err
		}
		s, err := studio.Open(studio.Config{Dir: o.dir, Font: font, FontIndex: o.fontIndex, Tables: map[string]*data.Table{"input": table}})
		if err != nil {
			return err
		}
		defer s.Close()
		o.brief.Table = "input"
		o.brief.Observe = t.observer(o)
		r, err := s.Brief(ctx, o.brief)
		return t.show(o, r, err)
	}
	s, err := o.suite(font)
	if err != nil {
		return err
	}
	defer s.Close()
	var extra []omnix.Tool
	if o.project != "" {
		project, err := o.openProject()
		if err != nil {
			return err
		}
		defer project.Close()
		extra = project.Tools()
	}
	if o.mcpURL != "" {
		remote, err := mcp.Connect(ctx, mcp.Config{Endpoint: o.mcpURL, Token: os.Getenv("OMNIX_MCP_TOKEN")})
		if err != nil {
			return err
		}
		defer remote.Close()
		if len(o.bindings) == 0 {
			return t.json(remote.Catalog())
		}
		var bindings []mcp.Binding
		for _, v := range o.bindings {
			alias, name, ok := strings.Cut(v, "=")
			if !ok || alias == "" || name == "" {
				return errors.New("expected -mcp-tool alias=remote_name")
			}
			bindings = append(bindings, mcp.Binding{Name: name, Alias: alias})
		}
		selected, err := remote.Tools(bindings...)
		if err != nil {
			return err
		}
		extra = append(extra, selected...)
	}
	tools := append(s.Tools(), extra...)
	seen := map[string]bool{}
	for _, tool := range tools {
		name := tool.Spec().Name
		if seen[name] {
			return fmt.Errorf("duplicate tool name %q", name)
		}
		seen[name] = true
	}
	for _, name := range o.allowed() {
		if !slices.ContainsFunc(tools, func(v omnix.Tool) bool { return v.Spec().Name == name }) {
			return fmt.Errorf("unknown or disabled tool %q in -allow", name)
		}
	}
	ctx = omnix.WithAllowedTools(ctx, o.allowed())
	if o.command == "call" || o.command == "tools" {
		return t.direct(ctx, o, rest, tools)
	}
	cfg, err := o.config()
	if err != nil {
		return err
	}
	cfg.Tools = extra
	cfg.Observe = t.observer(o)
	a, err := s.Agent(cfg)
	if err != nil {
		return err
	}
	task := omnix.Task{ForceOnRepair: o.forceOnRepair, Require: names(o.require), Deliver: names(o.deliver), Review: names(o.review)}
	switch o.command {
	case "resume":
		r, err := a.Resume(ctx)
		return t.show(o, r, err)
	case "chat":
		return t.chat(ctx, o, a, task, tools)
	}
	task.Prompt, err = t.arg(strings.Join(rest, " "))
	if err != nil {
		return err
	}
	r, err := a.Do(ctx, task)
	return t.show(o, r, err)
}

func (t terminal) direct(ctx context.Context, o options, args []string, tools []omnix.Tool) error {
	specs := []omnix.Spec{}
	allow := o.allowed()
	for _, tool := range tools {
		s := tool.Spec()
		if allow != nil && !slices.Contains(allow, s.Name) {
			continue
		}
		if o.command == "tools" {
			specs = append(specs, s)
			continue
		}
		if s.Name != args[0] {
			continue
		}
		raw := "{}"
		if len(args) > 1 {
			var err error
			raw, err = t.arg(args[1])
			if err != nil {
				return err
			}
		}
		v, err := tool.Invoke(ctx, json.RawMessage(raw))
		if err != nil {
			return err
		}
		return t.json(v)
	}
	if o.command == "tools" {
		return t.json(specs)
	}
	return fmt.Errorf("unknown or disabled tool %q, check omnix tools with the same flags", args[0])
}

func (t terminal) chat(ctx context.Context, o options, a *omnix.Agent, task omnix.Task, tools []omnix.Tool) error {
	if !o.events {
		fmt.Fprintln(t.log, "OmniX • /tools /status /reviews /uncertain /approve TICKET /deny TICKET /resume /discard /quit")
	}
	scanner := bufio.NewScanner(t.in)
	scanner.Buffer(make([]byte, 4096), 2<<20)
	var last error
	for {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if !o.events {
			fmt.Fprint(t.log, "> ")
		}
		if !scanner.Scan() {
			return errors.Join(scanner.Err(), last)
		}
		line := strings.TrimSpace(scanner.Text())
		var r omnix.Result
		var err error
		if action, ticket, ok := strings.Cut(line, " "); ok && (action == "/approve" || action == "/deny") {
			if err := a.Decide(ctx, strings.TrimSpace(ticket), action == "/approve"); err != nil {
				t.diagnostic(o, "cli_error", err.Error())
			} else {
				t.diagnostic(o, "hint", "Recorded. Use /resume after reviewing all calls.")
			}
			continue
		}
		switch line {
		case "":
			continue
		case "/quit", "/exit":
			return nil
		case "/tools":
			list := o
			list.command = "tools"
			if err = t.direct(ctx, list, nil, tools); err != nil {
				return err
			}
			continue
		case "/reviews", "/uncertain":
			if err := t.pending(ctx, a, line == "/reviews"); err != nil {
				return err
			}
			continue
		case "/status":
			v, e := a.Status(ctx)
			if e != nil {
				return e
			}
			if e = t.json(v); e != nil {
				return e
			}
			continue
		case "/discard":
			err = a.Discard(ctx)
		case "/resume":
			r, err = a.Resume(ctx)
		default:
			task.Prompt = line
			r, err = a.Do(ctx, task)
		}
		if line != "/discard" {
			err = t.show(o, r, err)
		}
		last = err
		if err != nil {
			t.diagnostic(o, "cli_error", err.Error())
		}
	}
}

func (t terminal) pending(ctx context.Context, a *omnix.Agent, review bool) error {
	if review {
		items, err := a.Reviews(ctx)
		if err != nil {
			return err
		}
		return t.json(append([]omnix.Review{}, items...))
	}
	calls, err := a.InDoubt(ctx)
	if err != nil {
		return err
	}
	return t.json(append([]omnix.Call{}, calls...))
}

func (t terminal) checkpoint(ctx context.Context, o options, args []string) error {
	if _, err := os.Stat(o.session); err != nil {
		return err
	}
	// Administrative commands can work without any provider or tool credentials.
	a, err := omnix.New(omnix.Config{Model: omnix.ModelFunc(func(context.Context, omnix.Request) (omnix.Reply, error) {
		return omnix.Reply{}, errors.New("no model for session administration")
	}), Store: omnix.FileStore(o.session)})
	if err != nil {
		return err
	}
	switch o.command {
	case "reviews", "uncertain":
		return t.pending(ctx, a, o.command == "reviews")
	case "approve", "deny":
		if err = a.Decide(ctx, args[0], o.command == "approve"); err != nil {
			return err
		}
	case "discard":
		if err = a.Discard(ctx); err != nil {
			return err
		}
	case "reconcile":
		raw, err := t.arg(args[0])
		if err != nil {
			return err
		}
		var rows []struct {
			ID       string          `json:"id"`
			Error    string          `json:"error"`
			Value    json.RawMessage `json:"value"`
			Delivery *omnix.Delivery `json:"delivery"`
		}
		d := json.NewDecoder(bytes.NewBufferString(raw))
		d.DisallowUnknownFields()
		if d.Decode(&rows) != nil || d.Decode(new(any)) != io.EOF || len(rows) == 0 {
			return errors.New("expected a nonempty array of {id, error|value|delivery}")
		}
		checked := make([]omnix.Resolution, len(rows))
		for i, row := range rows {
			fields := 0
			for _, b := range []bool{row.Error != "", row.Value != nil, row.Delivery != nil} {
				if b {
					fields++
				}
			}
			if fields != 1 {
				return errors.New("each outcome needs exactly one of error, value or delivery")
			}
			checked[i] = omnix.Resolution{ID: row.ID, Error: row.Error, Value: row.Value}
			if row.Delivery != nil {
				checked[i].Value = *row.Delivery
			}
		}
		if err = a.Reconcile(ctx, checked); err != nil {
			return err
		}
	}
	v, err := a.Status(ctx)
	if err != nil {
		return err
	}
	return t.json(v)
}
