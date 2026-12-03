package skills

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"
)

const (
	previewMarkdownBytes = 128 << 10
	previewDiffLines     = 512 // maximum per side for the quadratic line matcher
	previewFieldBytes    = 160
	previewSectionBytes  = 6 << 10
	previewBundleEntries = 2048
	previewBundleBytes   = 32 << 20
)

// updatePreview reads the already-checked scratch copy and the current
// install. It shows Markdown changes and reports bundle paths and execute-bit
// changes, never the contents of scripts or other resources.
func updatePreview(installed *os.Root, staged stagedInstall, scope Scope) string {
	newRoot, err := openSkillDir(staged.dir)
	if err != nil {
		return "Preview unavailable: could not open staged skill."
	}
	defer newRoot.Close()
	var out strings.Builder
	oldText, oldErr := readPreviewMarkdown(installed)
	var old Skill
	var parseErr error
	if oldErr == nil && oldText != "" {
		old, parseErr = ParseSkillFile([]byte(oldText), staged.skill.Name)
	}
	if oldErr != nil || parseErr != nil {
		out.WriteString("Frontmatter comparison unavailable: could not read or parse installed SKILL.md.\n")
	} else {
		oldVersion, oldHasVersion := old.Metadata["version"]
		newVersion, newHasVersion := staged.skill.Metadata["version"]
		if oldHasVersion || newHasVersion {
			fmt.Fprintf(&out, "metadata.version: %s -> %s\n",
				previewVersion(oldVersion, oldHasVersion), previewVersion(newVersion, newHasVersion))
		}
		writePreviewChanges(&out, "allowed-tools:", previewToolSet(old.AllowedTools), previewToolSet(staged.skill.AllowedTools))
	}

	before, beforeErr := previewBundle(installed, scope)
	after, afterErr := previewBundle(newRoot, scope)
	if beforeErr != nil || afterErr != nil {
		out.WriteString("Bundle: comparison unavailable (unreadable, non-regular, or exceeds preview limits).\n")
	} else {
		writePreviewBundleChanges(&out, before, after)
	}

	newText, newErr := readPreviewMarkdown(newRoot)
	if oldErr != nil || newErr != nil {
		out.WriteString("SKILL.md: line diff unavailable (unreadable, non-regular, or exceeds preview size limit).\n")
	} else if oldText != newText {
		writePreviewMarkdown(&out, oldText, newText)
	} else {
		out.WriteString("SKILL.md: no line changes.\n")
	}
	return strings.TrimSuffix(out.String(), "\n")
}

func previewVersion(value string, present bool) string {
	if !present {
		return "(not set)"
	}
	return previewQuote(value)
}

func previewQuote(value string) string {
	if len(value) <= previewFieldBytes {
		return strconv.Quote(value)
	}
	end := previewFieldBytes
	for end > 0 && !utf8.RuneStart(value[end]) {
		end--
	}
	return strconv.Quote(value[:end]) + " [truncated]"
}

// Every renderer uses trusted structural newlines and quoted untrusted values.
// The byte budget is per section so Markdown cannot crowd out script/tool changes.
type previewSection struct {
	out       *strings.Builder
	heading   string
	written   int
	truncated bool
}

func (s *previewSection) line(text string) bool {
	if s.truncated {
		return false
	}
	if s.written == 0 {
		s.out.WriteString(s.heading + "\n")
	}
	if s.written+len(text)+1 > previewSectionBytes {
		s.out.WriteString("  ... [preview truncated]\n")
		s.truncated = true
		return false
	}
	s.out.WriteString(text + "\n")
	s.written += len(text) + 1
	return true
}

func previewToolSet(tools []string) map[string]string {
	set := make(map[string]string, len(tools))
	for _, tool := range tools {
		set[tool] = ""
	}
	return set
}

func previewKeys[V any](before, after map[string]V) []string {
	keys := make([]string, 0, len(before)+len(after))
	for key := range before {
		keys = append(keys, key)
	}
	for key := range after {
		if _, ok := before[key]; !ok {
			keys = append(keys, key)
		}
	}
	slices.Sort(keys)
	return keys
}

func writePreviewChanges(out *strings.Builder, heading string, before, after map[string]string) {
	s := previewSection{out: out, heading: heading}
	for _, key := range previewKeys(before, after) {
		oldValue, hadKey := before[key]
		newValue, hasKey := after[key]
		var change string
		switch {
		case !hadKey:
			change = "added"
		case !hasKey:
			change = "removed"
		case oldValue != newValue:
			change = "modified"
		default:
			continue
		}
		if !s.line("  " + change + " " + previewQuote(key)) {
			break
		}
	}
}

var errPreviewLimit = errors.New("preview limit exceeded")

func readPreviewMarkdown(dir *os.Root) (string, error) {
	if dir == nil { // missing installation
		return "", nil
	}
	f, err := openRegular(dir, "SKILL.md")
	if errors.Is(err, fs.ErrNotExist) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, previewMarkdownBytes+1))
	if len(data) > previewMarkdownBytes {
		return "", errPreviewLimit
	}
	return string(data), err
}

// Use the same entry and execute-bit rules as the fingerprint, but bound
// reads for display. SKILL.md contents have their own bounded line diff.
func previewBundle(dir *os.Root, scope Scope) (map[string]bundleEntry, error) {
	files := map[string]bundleEntry{}
	if dir == nil {
		return files, nil
	}
	remaining := int64(previewBundleBytes)
	visited := 0
	err := walkBundle(dir, "", func(rel string, entry bundleEntry, f *os.File) error {
		visited++
		if visited > previewBundleEntries {
			return errPreviewLimit
		}
		if scope == ScopeProject {
			var tracked bool
			entry, tracked = projectEntry(entry)
			if !tracked {
				return nil
			}
		}
		if f != nil && rel != "SKILL.md" {
			digest, n, err := bundleDigest(io.LimitReader(f, remaining+1))
			if err != nil {
				return err
			}
			if n > remaining {
				return errPreviewLimit
			}
			remaining -= n
			entry.digest = digest
		}
		files[rel] = entry
		return nil
	})
	return files, err
}

func writePreviewBundleChanges(out *strings.Builder, before, after map[string]bundleEntry) {
	scripts := previewSection{out: out, heading: "scripts/:"}
	other := previewSection{out: out, heading: "Other bundle changes:"}
	keys := previewKeys(before, after)
	// Keep each section contiguous even when paths sort on either side of scripts/.
	for _, s := range []*previewSection{&scripts, &other} {
		for _, key := range keys {
			if (key == "scripts" || strings.HasPrefix(key, "scripts/")) != (s == &scripts) {
				continue
			}
			old, had := before[key]
			next, has := after[key]
			if key == "SKILL.md" && (!had || !has) && old.exec == 0 && next.exec == 0 {
				continue // ordinary Markdown addition/removal has its own line diff
			}
			label := key
			if (has && next.kind == 'd') || (!has && old.kind == 'd') {
				label += "/"
			}
			var change, detail string
			switch {
			case !had:
				change = "added"
				if next.kind == 'f' && next.exec != 0 {
					detail = fmt.Sprintf(" (execute bits: %03o)", next.exec)
				}
			case !has:
				change = "removed"
				if old.kind == 'f' && old.exec != 0 {
					detail = fmt.Sprintf(" (was executable: %03o)", old.exec)
				}
			case old != next:
				change = "modified"
				if old.kind != next.kind {
					detail = " (entry type changed)"
				}
				if old.exec != next.exec {
					detail += fmt.Sprintf(" (execute bits: %03o -> %03o)", old.exec, next.exec)
				}
			default:
				continue
			}
			if !s.line("  " + change + " " + previewQuote(label) + detail) {
				break
			}
		}
	}
}

func writePreviewMarkdown(out *strings.Builder, oldText, newText string) {
	// Keep line terminators in the comparison so adding or removing the
	// final newline is visible (and does not manufacture an empty line).
	oldLines := previewLines(oldText)
	newLines := previewLines(newText)
	start := 0
	for start < len(oldLines) && start < len(newLines) && oldLines[start] == newLines[start] {
		start++
	}
	for len(oldLines) > start && len(newLines) > start && oldLines[len(oldLines)-1] == newLines[len(newLines)-1] {
		oldLines, newLines = oldLines[:len(oldLines)-1], newLines[:len(newLines)-1]
	}
	oldLines, newLines = oldLines[start:], newLines[start:]
	s := previewSection{out: out, heading: "SKILL.md:\n--- installed/SKILL.md\n+++ staged/SKILL.md"}
	if len(oldLines) > previewDiffLines || len(newLines) > previewDiffLines {
		s.line("  ... [changed region too large for line matching; showing its start]")
		s.line(fmt.Sprintf("@@ old line %d, new line %d @@", start+1, start+1))
		for _, line := range oldLines[:min(12, len(oldLines))] {
			s.line(previewMarkdownLine("-", line))
		}
		for _, line := range newLines[:min(12, len(newLines))] {
			s.line(previewMarkdownLine("+", line))
		}
		return
	}

	// Longest common subsequence on the bounded remaining line ranges.
	width := len(newLines) + 1
	lcs := make([]uint16, (len(oldLines)+1)*width)
	for i := len(oldLines) - 1; i >= 0; i-- {
		for j := len(newLines) - 1; j >= 0; j-- {
			k := i*width + j
			if oldLines[i] == newLines[j] {
				lcs[k] = 1 + lcs[k+width+1]
			} else {
				lcs[k] = max(lcs[k+width], lcs[k+1])
			}
		}
	}
	inHunk := false
	for i, j := 0, 0; !s.truncated && (i < len(oldLines) || j < len(newLines)); {
		if i < len(oldLines) && j < len(newLines) && oldLines[i] == newLines[j] {
			i++
			j++
			inHunk = false
			continue
		}
		if !inHunk {
			s.line(fmt.Sprintf("@@ old line %d, new line %d @@", start+i+1, start+j+1))
			inHunk = true
		}
		k := i*width + j
		if i < len(oldLines) && (j == len(newLines) || lcs[k+width] >= lcs[k+1]) {
			s.line(previewMarkdownLine("-", oldLines[i]))
			i++
		} else {
			s.line(previewMarkdownLine("+", newLines[j]))
			j++
		}
	}
}

func previewLines(text string) []string {
	lines := strings.SplitAfter(text, "\n")
	if lines[len(lines)-1] == "" {
		return lines[:len(lines)-1]
	}
	return lines
}

func previewMarkdownLine(prefix, line string) string {
	text, terminated := strings.CutSuffix(line, "\n")
	if !terminated {
		return prefix + " " + previewQuote(text) + " [no final newline]"
	}
	return prefix + " " + previewQuote(text)
}
