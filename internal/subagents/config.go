package subagents

import (
	"bufio"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

// AgentConfig is one typed-subagent definition. The body of the source
// file becomes the child's system prompt; the frontmatter declares
// metadata + an optional tool allowlist + an optional model override.
type AgentConfig struct {
	Name        string   // subagent_type the parent uses in the Agent tool call
	Description string   // shown to the parent model as part of the Agent tool schema
	Tools       []string // nil inherits parent tools; a non-nil empty allowlist allows none
	Model       string   // optional adapter model override; empty means inherit parent's
	Prompt      string   // markdown body — used as the child's system prompt
	Background  bool     // when true, dispatches default to background unless the caller opts in to foreground
	Source      string   // "builtin" | "global" | "project" — diagnostics only
	SourcePath  string   // absolute path of the source file (empty for builtins)

	// MaxIterations optionally lowers this agent's iteration budget (frontmatter
	// `max_iterations`). 0 means the session default. It can only lower the
	// default, never raise it: children must stay bounded.
	MaxIterations int

	// DisallowedTools subtracts tools from whatever Tools (or inherit-all)
	// grants, frontmatter `disallowed_tools`. An entry is an exact tool name or
	// a wildcard (`git_*` or `*`). It always wins over Tools. An unresolved
	// `@group` denies all tools.
	DisallowedTools []string

	// UnknownKeys lists frontmatter keys the parser did not recognize, so the
	// loader can warn about typos (`max_iteration:`) instead of dropping them
	// silently.
	UnknownKeys []string
}

// knownFrontmatterKeys is the set of keys ParseAgentFile understands.
var knownFrontmatterKeys = map[string]bool{
	"name": true, "description": true, "tools": true, "model": true,
	"background": true, "max_iterations": true, "disallowed_tools": true,
}

// agentNamePattern matches the slug rules subagents follow:
// [a-z][a-z0-9-]* up to 64 chars. Conservative on purpose — names
// double as `subagent_type` schema values and as transcript filename
// prefixes, and a strict pattern eliminates a whole class of escaping
// concerns.
var agentNamePattern = regexp.MustCompile(`^[a-zA-Z][a-zA-Z0-9_-]{0,63}$`)

// ParseAgentFile parses one agents/*.md file into an AgentConfig.
// Returns an error when the frontmatter is missing or required fields
// are blank — the caller is expected to surface the error with the
// file path so the user can fix it.
//
// Frontmatter format (YAML-ish, deliberately tolerant of hand-edits;
// matches the approach internal/memory uses):
//
//	---
//	name: Explore
//	description: Fast read-only search agent for locating code.
//	tools: [read_file, grep, glob]      # optional; "*" or absent = inherit, [] = none
//	model: claude-haiku-4-5             # optional
//	---
//	<markdown body — used as the child's system prompt>
func ParseAgentFile(data []byte) (AgentConfig, error) {
	s := string(data)
	if !strings.HasPrefix(s, "---\n") {
		return AgentConfig{}, fmt.Errorf("missing frontmatter block (expected `---` on line 1)")
	}
	header, body, found := strings.Cut(s[4:], "\n---\n")
	if !found {
		return AgentConfig{}, fmt.Errorf("unterminated frontmatter block (expected closing `---`)")
	}
	cfg := AgentConfig{Prompt: strings.TrimLeft(body, "\n")}
	sc := bufio.NewScanner(strings.NewReader(header))
	for sc.Scan() {
		line := sc.Text()
		key, val, ok := strings.Cut(line, ":")
		if !ok {
			continue
		}
		key = strings.TrimSpace(key)
		val = strings.TrimSpace(val)
		switch key {
		case "name":
			cfg.Name = val
		case "description":
			cfg.Description = val
		case "tools":
			cfg.Tools = expandToolGroups(parseAllowlist(val))
		case "disallowed_tools":
			cfg.DisallowedTools = expandToolGroups(parseToolList(val))
		case "model":
			cfg.Model = val
		case "background":
			cfg.Background = parseBool(val)
		case "max_iterations":
			if n, err := strconv.Atoi(val); err == nil && n > 0 {
				cfg.MaxIterations = n
			}
		default:
			if key != "" && !strings.HasPrefix(key, "#") && !knownFrontmatterKeys[key] && !slices.Contains(cfg.UnknownKeys, key) {
				cfg.UnknownKeys = append(cfg.UnknownKeys, key)
			}
		}
	}
	if cfg.Name == "" {
		return AgentConfig{}, fmt.Errorf("frontmatter missing `name`")
	}
	if !agentNamePattern.MatchString(cfg.Name) {
		return AgentConfig{}, fmt.Errorf("invalid `name` %q (allowed: letters, digits, underscore, hyphen; max 64; must start with a letter)", cfg.Name)
	}
	if strings.TrimSpace(cfg.Prompt) == "" {
		return AgentConfig{}, fmt.Errorf("body is empty (expected the child's system prompt below the frontmatter)")
	}
	if cfg.Description == "" {
		// Synthesize a stub description so the model still sees something
		// reasonable in the schema. Better to ship than to fail validation
		// for a stylistic omission.
		cfg.Description = "Subagent: " + cfg.Name
	}
	return cfg, nil
}

// parseAllowlist normalizes a blank value or a standalone `*` to inherit-all.
// When mixed with other entries, `*` never widens the explicit allowlist.
func parseAllowlist(val string) []string {
	if strings.TrimSpace(val) == "" {
		return nil
	}
	tools := parseToolList(val)
	if slices.Contains(tools, "*") {
		tools = slices.DeleteFunc(tools, func(name string) bool { return name == "*" })
		if len(tools) == 0 {
			return nil
		}
	}
	return tools
}

// parseToolList accepts the YAML-flow list form (`[a, b, c]`) and
// space/comma-separated tokens, tolerating quotes and surrounding whitespace.
// It preserves wildcard tokens so `*` can also be used to deny all tools.
func parseToolList(val string) []string {
	val = strings.TrimSpace(val)
	if strings.HasPrefix(val, "[") && strings.HasSuffix(val, "]") {
		val = strings.TrimSuffix(strings.TrimPrefix(val, "["), "]")
	}
	parts := strings.FieldsFunc(val, func(r rune) bool {
		return r == ',' || r == ' ' || r == '\t'
	})
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		p = strings.Trim(p, "\"' \t")
		if p != "" {
			out = append(out, p)
		}
	}
	return out
}

// parseBool accepts the YAML truthy / falsy forms we care about for
// frontmatter scalar fields. Tolerant of quotes and case so a
// hand-edited `background: "true"` or `Background: YES` both parse.
// Unrecognized values fall through as false rather than erroring —
// matches the lenient style the rest of ParseAgentFile uses.
func parseBool(val string) bool {
	v := strings.ToLower(strings.Trim(val, "\"' \t"))
	switch v {
	case "true", "yes", "on", "1":
		return true
	}
	return false
}

// ToolAllowed reports whether the named tool should be exposed to the
// child registry. Unless denied, a tool is allowed when Tools is nil
// (inherit all) or the name matches an allowlist entry. Caller is still responsible
// for the unconditional Agent/exit_plan_mode exclusion — this method
// only encodes the per-config tool restrictions.
func (c AgentConfig) ToolAllowed(name string) bool {
	for _, d := range c.DisallowedTools {
		if isToolGroupReference(d) || toolPatternMatches(d, name) {
			return false
		}
	}
	if c.Tools == nil {
		return true
	}
	return slices.ContainsFunc(c.Tools, func(p string) bool {
		return !isToolGroupReference(p) && toolPatternMatches(p, name)
	})
}

// toolPatternMatches reports whether a tool-list entry matches name: an exact
// name, or a trailing-`*` prefix wildcard (`git_*`).
func toolPatternMatches(pattern, name string) bool {
	if pattern == name {
		return true
	}
	return strings.HasSuffix(pattern, "*") && strings.HasPrefix(name, strings.TrimSuffix(pattern, "*"))
}
