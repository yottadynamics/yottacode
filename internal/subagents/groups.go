package subagents

import "strings"

// toolGroups are named bundles a `tools:` / `disallowed_tools:` frontmatter
// list can reference as `@name`, so the stock definitions don't each copy
// 40 tool names and drift apart. Groups expand at parse time; unknown groups
// are left as-is so the loader can warn and the deny list can fail closed.
var toolGroups = map[string][]string{
	"read": {"read_file", "read_many_files", "grep", "glob", "list_dir", "list_project_structure"},
	"lsp-nav": {
		"lsp_status", "lsp_symbols", "lsp_document_symbols", "lsp_document_highlights",
		"lsp_selection_ranges", "lsp_definition", "lsp_type_definition", "lsp_implementation",
		"lsp_references", "lsp_hover", "lsp_signature_help", "lsp_diagnostics",
		"lsp_changed_files_diagnostics", "lsp_call_hierarchy", "lsp_impact",
	},
	"code-map": {
		"code_map", "code_symbols", "code_structure_projection", "code_dependencies",
		"code_dependents", "code_impact", "code_cycles", "code_map_diagram",
	},
	"write": {"write_file", "edit_file", "edit_anchored", "apply_hashline", "apply_diff", "mkdir", "copy_file", "move_file", "delete_file"},
	"git":   {"git_*"},
}

// ToolGroupNames returns the defined group names (for docs and tests).
func ToolGroupNames() []string {
	out := make([]string, 0, len(toolGroups))
	for k := range toolGroups {
		out = append(out, k)
	}
	return out
}

// ToolGroupMembers returns a group's members, or nil when it is unknown.
func ToolGroupMembers(name string) []string { return toolGroups[name] }

func isToolGroupReference(entry string) bool { return strings.HasPrefix(entry, "@") }

// expandToolGroups replaces `@group` entries with their members, de-duplicating
// while preserving first-seen order. nil in, nil out (inherit-all stays so).
func expandToolGroups(in []string) []string {
	if in == nil {
		return nil
	}
	seen := make(map[string]bool, len(in))
	out := make([]string, 0, len(in))
	add := func(n string) {
		if !seen[n] {
			seen[n] = true
			out = append(out, n)
		}
	}
	for _, n := range in {
		if isToolGroupReference(n) {
			if members, ok := toolGroups[n[1:]]; ok {
				for _, m := range members {
					add(m)
				}
				continue
			}
		}
		add(n)
	}
	return out
}
