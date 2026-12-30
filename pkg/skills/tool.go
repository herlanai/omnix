package skills

import (
	"context"

	"github.com/herlanai/omnix/pkg/tools"
)

// Tool exposes on-demand skill instructions through the ordinary tool
// pipeline. Pair it with CatalogText in the system prompt. Permissions are
// checked on every call, including after the registry has been refreshed.
func (t *SkillTool) Tool() *tools.Tool {
	return &tools.Tool{
		Name: "skill", ParallelSafe: true,
		Description: "Load instructions for a named skill from the available_skills catalog. This does not execute the skill or grant additional tools.",
		Schema: &tools.JsonSchemaNode{
			Type: tools.TypeObject, AdditionalProperties: new(false), Required: []string{"name"},
			Properties: map[string]*tools.JsonSchemaNode{
				"name": {Type: tools.TypeString, MinLength: new(1)},
			},
		},
		Execute: func(ctx context.Context, input map[string]any) (any, error) {
			if err := ctx.Err(); err != nil {
				return nil, err
			}
			name, _ := input["name"].(string)
			content, err := t.Resolve(name, true)
			if err != nil {
				return nil, err
			}
			return RenderContent(name, "omnix", content), nil
		},
	}
}
