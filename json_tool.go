package omnix

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"unicode/utf8"
)

// DefineJSON adapts a tool with an existing JSON schema and its own validator.
// Use Define for Go structs. The caller supplies semantic schema validation.
// Before validation, OmniX requires a UTF-8 object with no duplicate fields.
// Neither the validator nor the callback receives agent-owned byte slices.
func DefineJSON(spec Spec, validate func(json.RawMessage) error, run func(context.Context, json.RawMessage) (any, error)) Tool {
	spec.Parameters = slices.Clone(spec.Parameters)
	tool := Tool{spec: spec}
	if validate == nil || run == nil || uniqueObject(spec.Parameters) != nil {
		tool.err = errors.New("expected a JSON schema object, a validator and a handler")
		return tool
	}
	tool.prepare = func(b json.RawMessage) (invocation, error) {
		if err := uniqueObject(b); err != nil {
			return nil, err
		}
		if err := validate(slices.Clone(b)); err != nil {
			return nil, err
		}
		raw := slices.Clone(b)
		return func(ctx context.Context) (any, error) { return run(ctx, raw) }, nil
	}
	return tool
}

func uniqueObject(raw []byte) error {
	b := bytes.TrimSpace(raw)
	if len(b) == 0 || b[0] != '{' || !utf8.Valid(raw) || !json.Valid(raw) {
		return errors.New("expected a JSON object")
	}
	d := json.NewDecoder(bytes.NewReader(b))
	d.UseNumber()
	return checkKeys(d, 0)
}

func checkKeys(d *json.Decoder, depth int) error {
	if depth > 64 {
		return errors.New("JSON exceeds 64 levels")
	}
	tok, err := d.Token()
	if err != nil {
		return err
	}
	switch tok {
	case json.Delim('{'):
		keys := map[string]struct{}{}
		for d.More() {
			key, err := d.Token()
			if err != nil {
				return err
			}
			name, ok := key.(string)
			if !ok {
				return errors.New("expected field name")
			}
			if _, dup := keys[name]; dup {
				return fmt.Errorf("duplicate field %q", name)
			}
			keys[name] = struct{}{}
			if err := checkKeys(d, depth+1); err != nil {
				return err
			}
		}
		_, err = d.Token()
	case json.Delim('['):
		for d.More() {
			if err := checkKeys(d, depth+1); err != nil {
				return err
			}
		}
		_, err = d.Token()
	}
	return err
}
