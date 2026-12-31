package omnix

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"reflect"
	"slices"
	"strings"
	"time"
	"unicode/utf8"
)

type invocation func(context.Context) (any, error)

// Tool bundles a provider schema with its matching input decoder. Definitions
// are immutable values. Registration errors are reported together with the
// tool name by New. The zero value is invalid.
type Tool struct {
	spec     Spec
	prepare  func(json.RawMessage) (invocation, error)
	parallel bool
	maxCalls int
	memoize  bool
	timeout  time.Duration
	err      error
}

// Parallel permits execution alongside adjacent parallel tools. Only opt in
// when the implementation and its dependencies are safe to run concurrently.
func (t Tool) Parallel() Tool { t.parallel = true; return t }

// Memoize reuses a successful result for the same compact JSON input within
// this task. Field order is significant. Only use this with immutable inputs
// and scope-independent results. Authorization and budgets apply to every
// request, including reused ones. Failures are never cached.
func (t Tool) Memoize() Tool { t.memoize = true; return t }

// Timeout sets a cooperative per-call deadline. A tool must honor its context.
func (t Tool) Timeout(d time.Duration) Tool { t.timeout = d; return t }

// MaxCalls bounds attempts for this tool across one task, including
// denials, failed runs and resumed calls. Zero uses only the overall budget.
func (t Tool) MaxCalls(n int) Tool {
	if n < 0 {
		t.err = errors.New("negative tool call limit")
	}
	t.maxCalls = n
	return t
}

// Invoke executes one tool directly as a trusted host. It honors context
// scope, input validation and the tool timeout. Use an Agent for additional
// authorization, per-task budgets, conversation history and checkpointing.
func (t Tool) Invoke(ctx context.Context, input json.RawMessage) (any, error) {
	if t.err != nil {
		return nil, t.err
	}
	if !validName.MatchString(t.spec.Name) || t.prepare == nil || t.timeout < 0 || !allowed(ctx, t.spec.Name) {
		return nil, errors.New("omnix: invalid or unavailable tool")
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if !utf8.Valid(input) {
		return nil, errors.New("omnix: input is not UTF-8")
	}
	fn, err := t.prepare(input)
	if err != nil {
		return nil, fmt.Errorf("invalid input to %s: %w", t.spec.Name, err)
	}
	return execute(ctx, t, fn)
}

func (t Tool) Spec() Spec {
	s := t.spec
	s.Parameters = slices.Clone(s.Parameters)
	return s
}

// Define derives a closed JSON schema from a struct. Exported fields use
// json tags. omitempty and omitzero mean optional. doc explains a field and
// enum restricts a string to comma-separated values. Nested structs and
// slices are supported. Custom JSON decoders and embedded fields are rejected.
func Define[I, O any](name, description string, fn func(context.Context, I) (O, error)) Tool {
	t := Tool{spec: Spec{Name: name, Description: description}}
	if fn == nil {
		t.err = errors.New("nil function")
		return t
	}
	typ := reflect.TypeFor[I]()
	if typ.Kind() != reflect.Struct {
		t.err = errors.New("input must be a struct")
		return t
	}
	schema, err := describe(typ, 0)
	if err != nil {
		t.err = err
		return t
	}
	t.spec.Parameters, t.err = json.Marshal(schema)
	t.prepare = func(raw json.RawMessage) (invocation, error) {
		dec := json.NewDecoder(bytes.NewReader(raw))
		dec.UseNumber()
		if err := schema.check(dec); err != nil {
			return nil, err
		}
		if _, err := dec.Token(); err != io.EOF {
			return nil, errors.New("trailing input")
		}
		var input I
		if err := json.Unmarshal(raw, &input); err != nil {
			return nil, err
		}
		return func(ctx context.Context) (any, error) { return fn(ctx, input) }, nil
	}
	return t
}

type parameter struct {
	Type       string                `json:"type"`
	Doc        string                `json:"description,omitempty"`
	Enum       []string              `json:"enum,omitempty"`
	Properties map[string]*parameter `json:"properties,omitzero"`
	Required   []string              `json:"required,omitempty"`
	Extra      *bool                 `json:"additionalProperties,omitempty"`
	Items      *parameter            `json:"items,omitempty"`
}

func describe(t reflect.Type, depth int) (*parameter, error) {
	if depth > 16 {
		return nil, errors.New("input type is recursive or too deeply nested")
	}
	if reflect.PointerTo(t).Implements(reflect.TypeFor[json.Unmarshaler]()) {
		return nil, fmt.Errorf("custom JSON decoder for %s is unsupported", t)
	}
	p := new(parameter)
	switch t.Kind() {
	case reflect.String:
		p.Type = "string"
	case reflect.Bool:
		p.Type = "boolean"
	case reflect.Float32, reflect.Float64:
		p.Type = "number"
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64, reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64:
		p.Type = "integer"
	case reflect.Slice:
		if t.Elem().Kind() == reflect.Uint8 {
			return nil, errors.New("use an explicit string for binary data")
		}
		items, err := describe(t.Elem(), depth+1)
		if err != nil {
			return nil, err
		}
		p.Type = "array"
		p.Items = items
	case reflect.Struct:
		p.Type = "object"
		p.Properties = map[string]*parameter{}
		p.Extra = new(bool)
		for f := range t.Fields() {
			if !f.IsExported() || f.Tag.Get("json") == "-" {
				continue
			}
			if f.Anonymous {
				return nil, fmt.Errorf("embedded field %s is unsupported", f.Name)
			}
			parts := strings.Split(f.Tag.Get("json"), ",")
			name := parts[0]
			if name == "" {
				name = f.Name
			}
			if _, ok := p.Properties[name]; ok || slices.Contains(parts[1:], "string") {
				return nil, fmt.Errorf("invalid or duplicate field %q", name)
			}
			child, err := describe(f.Type, depth+1)
			if err != nil {
				return nil, fmt.Errorf("%s: %w", name, err)
			}
			child.Doc = f.Tag.Get("doc")
			if vals := f.Tag.Get("enum"); vals != "" {
				if child.Type != "string" {
					return nil, fmt.Errorf("enum on non-string field %s", name)
				}
				child.Enum = strings.Split(vals, ",")
			}
			p.Properties[name] = child
			if !slices.Contains(parts[1:], "omitempty") && !slices.Contains(parts[1:], "omitzero") {
				p.Required = append(p.Required, name)
			}
		}
	default:
		return nil, fmt.Errorf("unsupported input type %s", t)
	}
	return p, nil
}

// Check exact field spelling, duplicate keys, null, missing fields and enums
// before the typed decoder checks concrete numeric ranges.
func (p *parameter) check(d *json.Decoder) error {
	tok, err := d.Token()
	if err != nil {
		return err
	}
	switch p.Type {
	case "object":
		if tok != json.Delim('{') {
			return errors.New("expected an object")
		}
		seen := map[string]bool{}
		for d.More() {
			key, err := d.Token()
			if err != nil {
				return err
			}
			name, _ := key.(string)
			child := p.Properties[name]
			if child == nil || seen[name] {
				return fmt.Errorf("unknown or duplicate field %q", name)
			}
			seen[name] = true
			if err := child.check(d); err != nil {
				return fmt.Errorf("%s: %w", name, err)
			}
		}
		for _, name := range p.Required {
			if !seen[name] {
				return fmt.Errorf("missing field %q", name)
			}
		}
		_, err = d.Token()
		return err
	case "array":
		if tok != json.Delim('[') {
			return errors.New("expected an array")
		}
		for i := 0; d.More(); i++ {
			if err := p.Items.check(d); err != nil {
				return fmt.Errorf("[%d]: %w", i, err)
			}
		}
		_, err = d.Token()
		return err
	case "string":
		v, ok := tok.(string)
		if !ok {
			return errors.New("expected a string")
		}
		if len(p.Enum) > 0 && !slices.Contains(p.Enum, v) {
			return fmt.Errorf("expected one of %v", p.Enum)
		}
	case "boolean":
		if _, ok := tok.(bool); !ok {
			return errors.New("expected a boolean")
		}
	default:
		if _, ok := tok.(json.Number); !ok {
			return fmt.Errorf("expected %s", p.Type)
		}
	}
	return nil
}
