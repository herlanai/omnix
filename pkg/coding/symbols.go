package coding

import (
	"context"
	"go/ast"
	"go/parser"
	"go/token"

	"github.com/herlanai/omnix/pkg/tools"
)

// SymbolsTool maps Go declarations to source locations without loading
// dependencies, running project code, or recording file observations.
func (w *Workspace) SymbolsTool() *tools.Tool {
	return &tools.Tool{
		Name: "symbols", ParallelSafe: true,
		Description: "Locate package-level Go types, functions, methods, variables and constants recursively in .go files. Returns path:line: kind name. Use read_file before editing.",
		Schema:      objectSchema(queryProperties("Optional literal substring of a declaration name, including method receivers, e.g. Workspace.Open.")),
		Execute: func(ctx context.Context, input map[string]any) (any, error) {
			return w.scan(ctx, input, scanGoSymbols)
		},
	}
}

func (s *fileScan) symbols(ctx context.Context, file, content string) error {
	files := token.NewFileSet()
	tree, err := parser.ParseFile(files, file, content, parser.SkipObjectResolution)
	if err != nil {
		s.invalidGo++
		return ctx.Err()
	}
	emit := func(kind, receiver string, id *ast.Ident) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		if id.Name == "_" {
			return nil
		}
		// Ignore //line directives. Agents need the physical read_file offset.
		line := files.PositionFor(id.Pos(), false).Line
		return s.add(file, line, kind+" ", receiver+id.Name)
	}
	for _, decl := range tree.Decls {
		switch d := decl.(type) {
		case *ast.FuncDecl:
			kind, receiver := "func", ""
			if d.Recv != nil && len(d.Recv.List) != 0 {
				kind, receiver = "method", receiverPrefix(d.Recv.List[0].Type)
			}
			if err := emit(kind, receiver, d.Name); err != nil {
				return err
			}
		case *ast.GenDecl:
			for _, spec := range d.Specs {
				switch x := spec.(type) {
				case *ast.TypeSpec:
					if err := emit("type", "", x.Name); err != nil {
						return err
					}
				case *ast.ValueSpec:
					for _, id := range x.Names {
						if err := emit(d.Tok.String(), "", id); err != nil {
							return err
						}
					}
				}
			}
		}
	}
	return ctx.Err()
}

// receiverPrefix normalizes pointer and generic receivers to the declared
// type name, e.g. (*Cache[K, V]).Get is indexed as Cache.Get.
func receiverPrefix(expr ast.Expr) string {
	for {
		switch x := ast.Unparen(expr).(type) {
		case *ast.Ident:
			return x.Name + "."
		case *ast.StarExpr:
			expr = x.X
		case *ast.IndexExpr:
			expr = x.X
		case *ast.IndexListExpr:
			expr = x.X
		default:
			return ""
		}
	}
}
