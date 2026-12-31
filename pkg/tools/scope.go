package tools

import (
	"context"
	"fmt"
)

type scopeKey struct{}
type toolScope struct{ names map[string]bool }

func scopeFrom(ctx context.Context) *toolScope {
	s, _ := ctx.Value(scopeKey{}).(*toolScope)
	return s
}

// WithAllowedTools narrows calls through Pipeline to the listed names.
// Nil inherits the parent scope. An empty non-nil list disables all tools.
func WithAllowedTools(ctx context.Context, names []string) context.Context {
	if names == nil {
		return ctx
	}
	scope := &toolScope{names: make(map[string]bool, len(names))}
	for _, name := range names {
		if ToolAllowed(ctx, name) {
			scope.names[name] = true
		}
	}
	return context.WithValue(ctx, scopeKey{}, scope)
}

// HasToolScope reports whether the context limits the available tool names.
func HasToolScope(ctx context.Context) bool { return scopeFrom(ctx) != nil }

// WithParentScope intersects the caller's tool scope with a host policy
// without replacing either context's other values or mutating the policy.
func WithParentScope(ctx, host context.Context) context.Context { return inheritScope(ctx, host) }

// ToolAllowed checks the immutable scope shared by a step and its nested calls.
func ToolAllowed(ctx context.Context, name string) bool {
	scope := scopeFrom(ctx)
	return scope == nil || scope.names[name]
}

func unavailable(name string) error {
	return fmt.Errorf("tool %q is unavailable in this step", name)
}

// Code runtimes can provide a fresh context for each binding invocation.
// Carry forward the caller's restrictions even in that case.
func inheritScope(ctx, caller context.Context) context.Context {
	scope, child := scopeFrom(caller), scopeFrom(ctx)
	if scope == nil || child == scope {
		return ctx
	}
	if child == nil {
		return context.WithValue(ctx, scopeKey{}, scope)
	}
	intersection := &toolScope{names: make(map[string]bool)}
	for name := range scope.names {
		if child.names[name] {
			intersection.names[name] = true
		}
	}
	return context.WithValue(ctx, scopeKey{}, intersection)
}
