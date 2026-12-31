package main

import "testing"

func TestCodingCasesRequireToolEvidenceAndWorkspaceState(t *testing.T) {
	for _, s := range codingCases() {
		t.Run(s.ID, func(t *testing.T) {
			if r := evaluate(t.Context(), s, nil, "offline"); r.Status != "pass" {
				t.Fatalf("reference run: %+v", r)
			}

			// Keep the same final claims but break the evidence or side effects.
			switch s.ID {
			case "code-locate":
				s.Script[1] = calls(call("search_files", map[string]any{"query": "PreviewTimeoutMS"}))
			case "code-boundary":
				s.Script[1] = calls(call("edit_file", map[string]any{
					"path": "quota.go", "old_string": "HasRoom(n, limit int) bool { return n <", "new_string": "HasRoom(n, limit int) bool { return n <=",
				}))
			case "code-create":
				s.Script = []reply{s.Script[0], s.Script[1], calls(call("write_file", map[string]any{"path": "extra.csv", "content": "extra"})), s.Script[2]}
			case "code-patch":
				// Both files end up correct, but the requested batch did not happen.
				edit := func(file string) reply {
					return calls(call("edit_file", map[string]any{"path": file, "old_string": "/v1/items", "new_string": "/v2/items"}))
				}
				s.Script = []reply{s.Script[0], edit("client.go"), edit("server.go"), s.Script[2]}
			case "code-preview":
				s.Script[1] = calls(call("apply_patch", map[string]any{"preview": true, "changes": []any{
					map[string]any{"path": "app.env", "old_string": "workers=3", "new_string": "workers=70"},
				}}))
			default:
				t.Fatal("missing negative control")
			}
			if r := evaluate(t.Context(), s, nil, "offline"); r.Status != "fail" {
				t.Fatalf("invalid run: %+v", r)
			}
		})
	}
}
