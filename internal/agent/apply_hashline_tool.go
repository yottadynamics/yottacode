package agent

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"strings"

	"github.com/yottadynamics/yottacode/internal/edit/hashline"
	lspci "github.com/yottadynamics/yottacode/internal/lsp"
)

// ApplyHashlineTool applies file edits only after validating a content hash
// anchor captured from a previous read. It is stricter than apply_diff: stale
// anchors return recoverable errors instead of falling back to fuzzy patching.
type ApplyHashlineTool struct {
	Cwd        *CwdRef
	WriteOpts  WritePathOptions
	LSPManager *lspci.Manager
	LSPServers map[string][]string
}

func (t *ApplyHashlineTool) Name() string { return "apply_hashline" }

func (t *ApplyHashlineTool) Description() string {
	return "Apply hash-anchored text edits to one file, addressing each hunk either by byte span or by line. Byte span: offset, length, hash, and old copied from a `# hashline` receipt (read_file or read_many_files with anchors=true, or a syntax_range receipt); length must be old's byte length, and old must end with a newline exactly when the receipt says ends_with_newline=true. Line: anchor set to the exact `line#hash` token read_file/read_many_files print before each line when anchors=true (e.g. \"42#a1b2c3d4\") or that edit_anchored accepts; no offset, length, hash, or old needed — only the one touched line has to be identified, not the whole read window. Either way, new is the replacement, possibly empty (deletes the line for an anchor hunk). To insert, anchor on adjacent text: for a byte hunk, set old to a neighbouring line and new to that line plus the addition; for a line hunk, set new to the anchored line's own text plus the addition (an empty old, or an anchor with no new, is rejected). In files that use CRLF line endings, old/new (or an anchor hunk's new) may use plain newlines; they are matched to the file. Mutating application requires approval, validates the write path, and rejects stale or ambiguous anchors with a re-read range instead of guessing."
}

func (t *ApplyHashlineTool) Schema() map[string]any {
	hunkProps := map[string]any{
		"anchor":  map[string]any{"type": "string", "description": "Line-addressed alternative to offset/length/hash/old: the exact \"line#hash\" token from a read_file/read_many_files anchors=true receipt or from edit_anchored. Do not combine with offset/length/hash/old; omit those fields (empty or zero values are ignored)."},
		"offset":  map[string]any{"type": "integer", "description": "Byte offset from the receipt; omit if using anchor"},
		"length":  map[string]any{"type": "integer", "description": "Byte length from the receipt; must equal the byte length of old; omit if using anchor"},
		"hash":    map[string]any{"type": "string", "description": "16 lowercase hex characters copied from the receipt; do not compute it; omit if using anchor"},
		"old":     map[string]any{"type": "string", "description": "Exact text of the receipt's span, including the final newline when ends_with_newline=true; non-empty; omit if using anchor"},
		"receipt": map[string]any{"type": "object", "description": "Exact receipt returned by an anchored read; preferred over copying byte fields"},
		"new":     map[string]any{"type": "string", "description": "Replacement text, possibly empty"},
		"op":      map[string]any{"type": "string", "description": "Optional operation label"},
	}
	return map[string]any{
		"type": "object",
		"properties": map[string]any{
			"path":    map[string]any{"type": "string", "description": "File to edit (absolute or cwd-relative)"},
			"anchor":  hunkProps["anchor"],
			"offset":  hunkProps["offset"],
			"length":  hunkProps["length"],
			"hash":    hunkProps["hash"],
			"old":     hunkProps["old"],
			"new":     hunkProps["new"],
			"op":      hunkProps["op"],
			"receipt": map[string]any{"type": "object", "description": "Exact receipt returned by an anchored read; preferred over copying byte fields"},

			"hunks": map[string]any{
				"type":        "array",
				"description": "Multiple hashline hunks, each either anchor-addressed or byte-addressed. If omitted, the top-level fields form one hunk.",
				"items": map[string]any{
					"type":       "object",
					"properties": hunkProps,
					"required":   []string{"new"},
				},
			},
		},
		"required": []string{"path"},
	}
}

func (t *ApplyHashlineTool) RequiresApproval(string) bool { return true }

// PrevalidateArgs rejects malformed hashline calls before permission evaluation
// or approval. The target path is intentionally required at the top level: a
// receipt or hunk-local value must never implicitly choose the file to mutate.
func (t *ApplyHashlineTool) PrevalidateArgs(argsJSON string) error {
	a, err := parseApplyHashlineArgs(argsJSON)
	if err != nil {
		return fmt.Errorf("apply_hashline: invalid args: %w", err)
	}
	if strings.TrimSpace(a.Path) == "" {
		return fmt.Errorf("apply_hashline: path must be a non-empty top-level field")
	}
	return nil
}

// PathsToSnapshot reports the target file so checkpoints can restore the
// pre-edit content if the approved patch needs to be rewound.
func (t *ApplyHashlineTool) PathsToSnapshot(cwd, argsJSON string) []string {
	var a applyHashlineArgs
	if err := json.Unmarshal([]byte(argsJSON), &a); err != nil || a.Path == "" {
		return nil
	}
	return []string{resolvePath(cwd, a.Path)}
}

func (t *ApplyHashlineTool) PreviewCall(argsJSON string) string {
	a, _ := parseApplyHashlineArgs(argsJSON)
	count := len(a.Hunks)
	if count == 0 && (a.Hash != "" || a.LineAnchor != "") {
		count = 1
	}
	return fmt.Sprintf("apply_hashline(%s, %d hunks)", a.Path, count)
}

func (t *ApplyHashlineTool) Execute(ctx context.Context, argsJSON string) (string, error) {
	if err := t.PrevalidateArgs(argsJSON); err != nil {
		return "", err
	}
	var preview applyHashlineArgs
	if err := json.Unmarshal([]byte(argsJSON), &preview); err != nil {
		return "", fmt.Errorf("apply_hashline: invalid args: %w", err)
	}
	cwd := t.Cwd.Get()
	p := resolvePath(cwd, preview.Path)
	return withEditPathLock(p, func() (string, error) {
		return t.executeUnlocked(ctx, argsJSON, p, cwd)
	})
}

func (t *ApplyHashlineTool) executeUnlocked(ctx context.Context, argsJSON, resolvedPath, resolvedCwd string) (string, error) {
	a, err := parseApplyHashlineArgs(argsJSON)
	if err != nil {
		return "", fmt.Errorf("apply_hashline: invalid args: %w", err)
	}
	if strings.TrimSpace(a.Path) == "" {
		return "", fmt.Errorf("apply_hashline: path is required")
	}
	p := resolvedPath
	if err := ValidateWritePath(p, t.WriteOpts); err != nil {
		return "", fmt.Errorf("apply_hashline: %w", err)
	}
	oldBytes, err := hashline.ReadFileForEdit(p)
	if err != nil {
		return "", formatHashlineApplyError(err)
	}
	// Hunk resolution needs the current file bytes: a line-anchored hunk's
	// offset, length, and hash are all derived fresh from oldBytes rather
	// than supplied by the model, so it can only run after the read.
	parsed, relocated, err := a.resolveHunks(oldBytes, resolvedCwd)
	if err != nil {
		return "", formatHashlineApplyError(err)
	}
	out, err := hashline.Apply(oldBytes, alignHunkEOL(oldBytes, parsed))
	if err != nil {
		return "", formatHashlineApplyError(err)
	}
	if string(oldBytes) == string(out) {
		return "", fmt.Errorf("apply_hashline: no changes produced")
	}
	if err := hashline.ReplaceFileIfUnchanged(p, oldBytes, out); err != nil {
		return "", formatHashlineApplyError(err)
	}
	msg := fmt.Sprintf("applied %d hashline hunk(s) to %s\n", len(parsed), p)
	if len(relocated) > 0 {
		msg += fmt.Sprintf("note: stale anchor(s) relocated by matching their text (original line → current line): %s. Re-read before further edits to this file\n", strings.Join(relocated, ", "))
	}
	msg += boundedUnifiedDiff(p, string(oldBytes), string(out), 2, 80)
	if note := notifyLSPFileChanged(ctx, t.Cwd, t.LSPManager, t.LSPServers, p, string(out)); note != "" {
		msg += note
	}
	return msg, nil
}

// alignHunkEOL reconciles line endings between what the model sent and a CRLF
// file. A model reading CRLF text emits plain newlines (it cannot reliably
// reproduce invisible carriage returns), while the receipt hashes the real
// bytes. The hashline library stays byte-exact; this adapts the hunks first:
//
//   - old is used exactly as sent when it already matches its hash. Only when
//     it does not, and its CRLF form does, is the CRLF form used, so a genuine
//     mismatch is never masked.
//   - new is converted to CRLF when old was CRLF-only or had no newline at all,
//     so an edit cannot leave the file with mixed endings. If old itself was
//     mixed, the model is managing endings and new is left untouched.
//
// LF files are never touched: converting toward CRLF only, and only in files
// that are predominantly CRLF, avoids guessing at intent elsewhere.
func alignHunkEOL(src []byte, hunks []hashline.Hunk) []hashline.Hunk {
	crlf := bytes.Count(src, []byte("\r\n"))
	if crlf <= bytes.Count(src, []byte("\n"))-crlf {
		return hunks
	}
	out := make([]hashline.Hunk, len(hunks))
	for i, h := range hunks {
		out[i] = h
		converted := false
		if spanHash(h.Old) != h.Anchor.Hash {
			if cand := toCRLF(h.Old); spanHash(cand) == h.Anchor.Hash {
				out[i].Old, converted = cand, true
			}
		}
		if converted || !hasBareLF(out[i].Old) {
			out[i].New = toCRLF(h.New)
		}
	}
	return out
}

func spanHash(b []byte) string {
	a, err := hashline.HashSpan(b, 0, len(b))
	if err != nil {
		return ""
	}
	return a.Hash
}

// toCRLF converts every line ending to CRLF; it is idempotent.
func toCRLF(b []byte) []byte {
	return bytes.ReplaceAll(bytes.ReplaceAll(b, []byte("\r\n"), []byte("\n")), []byte("\n"), []byte("\r\n"))
}

// hasBareLF reports whether b contains a newline not preceded by a carriage return.
func hasBareLF(b []byte) bool {
	for i, c := range b {
		if c == '\n' && (i == 0 || b[i-1] != '\r') {
			return true
		}
	}
	return false
}

type applyHashlineArgs struct {
	Path       string              `json:"path"`
	Offset     int                 `json:"offset"`
	Length     int                 `json:"length"`
	Hash       string              `json:"hash"`
	Old        string              `json:"old"`
	New        string              `json:"new"`
	Op         string              `json:"op"`
	LineAnchor string              `json:"anchor"`
	Receipt    json.RawMessage     `json:"receipt"`
	Hunks      []applyHashlineHunk `json:"hunks"`
}

type applyHashlineHunk struct {
	Offset     int             `json:"offset"`
	Length     int             `json:"length"`
	Hash       string          `json:"hash"`
	Old        string          `json:"old"`
	Receipt    json.RawMessage `json:"receipt"`
	New        string          `json:"new"`
	Op         string          `json:"op"`
	LineAnchor string          `json:"anchor"`
}

func parseApplyHashlineArgs(argsJSON string) (applyHashlineArgs, error) {
	var a applyHashlineArgs
	if err := json.Unmarshal([]byte(argsJSON), &a); err != nil {
		return applyHashlineArgs{}, err
	}
	return a, nil
}

// resolveHunks validates the parsed args and builds concrete hashline.Hunks
// against src, the file's current bytes. A byte-addressed hunk (hash set)
// becomes a Hunk exactly as before. A line-addressed hunk (anchor set) is
// resolved against src first via resolveLineAnchor: its byte span, old text,
// and hash are all derived fresh from the current file, so a caller never
// needs to reproduce (or even see) anything beyond the one line it is
// touching — no replaying a whole read window to change one line inside it.
// A resolution failure (stale line, changed content, ambiguous bare hash,
// malformed token) is wrapped as a recoverable hashline.ApplyError so it
// reaches the model with the same "re-read and retry" guidance a stale byte
// offset gets.
func (a applyHashlineArgs) resolveHunks(src []byte, cwd string) ([]hashline.Hunk, []string, error) {
	raw := a.Hunks
	if len(raw) == 0 {
		if a.Receipt != nil && a.LineAnchor == "" && a.Hash == "" {
			receipt, err := parseEditReceipt(a.Receipt)
			if err != nil {
				return nil, nil, err
			}
			a.Offset, a.Length, a.Hash, a.Old = receipt.Offset, receipt.Length, receipt.Hash, receipt.Old
		}
		if a.Hash == "" && a.LineAnchor == "" {
			return nil, nil, fmt.Errorf("either hunks, a top-level anchor, a receipt, or top-level offset/length/hash/old is required")
		}
		raw = []applyHashlineHunk{{Offset: a.Offset, Length: a.Length, Hash: a.Hash, Old: a.Old, New: a.New, Op: a.Op, LineAnchor: a.LineAnchor}}
	}
	for i := range raw {
		if len(raw[i].Receipt) > 0 {
			if raw[i].LineAnchor != "" || raw[i].Hash != "" || raw[i].Offset != 0 || raw[i].Length != 0 || raw[i].Old != "" {
				return nil, nil, fmt.Errorf("hunk %d specifies receipt together with another addressing mode", i)
			}
			receipt, err := parseEditReceipt(raw[i].Receipt)
			if err != nil {
				return nil, nil, fmt.Errorf("hunk %d: %w", i, err)
			}
			if receipt.Path != "" && filepath.Clean(resolvePath(cwd, receipt.Path)) != filepath.Clean(resolvePath(cwd, a.Path)) {
				return nil, nil, fmt.Errorf("hunk %d receipt path %q does not match edit path %q", i, receipt.Path, a.Path)
			}
			raw[i].Offset, raw[i].Length, raw[i].Hash, raw[i].Old = receipt.Offset, receipt.Length, receipt.Hash, receipt.Old
		}
	}
	out := make([]hashline.Hunk, 0, len(raw))
	var relocated []string
	for i, h := range raw {
		if h.Op != "" {
			switch h.Op {
			case "replace", "insert", "delete":
			default:
				return nil, nil, fmt.Errorf("hunk %d op must be replace, insert, or delete", i)
			}
		}
		switch {
		case h.LineAnchor != "" && hasByteAddressFields(h):
			return nil, nil, fmt.Errorf("hunk %d specifies both anchor and offset/length/hash/old; use one addressing mode", i)
		case h.LineAnchor != "":
			offset, length, moved, err := resolveLineAnchorDetail(src, h.LineAnchor)
			if err != nil {
				return nil, nil, &hashline.ApplyError{Kind: hashline.ErrStaleAnchor, Message: fmt.Sprintf("hunk %d: %s", i, err.Error())}
			}
			if moved != "" {
				relocated = append(relocated, moved)
			}
			anchor, err := hashline.HashSpan(src, offset, length)
			if err != nil {
				return nil, nil, err
			}
			anchor.Path = a.Path
			out = append(out, hashline.Hunk{
				Anchor: anchor,
				Old:    append([]byte(nil), src[offset:offset+length]...),
				New:    []byte(h.New),
			})
		case h.Hash != "":
			out = append(out, hashline.Hunk{
				Anchor: hashline.Anchor{Path: a.Path, Offset: h.Offset, Length: h.Length, Hash: h.Hash},
				Old:    []byte(h.Old),
				New:    []byte(h.New),
			})
		default:
			return nil, nil, fmt.Errorf("hunk %d requires either anchor or hash", i)
		}
	}
	return out, relocated, nil
}

// hasByteAddressFields reports whether a hunk carries a meaningful
// byte-addressed field. Empty/zero values are treated as omitted: models that
// fill every schema field send "hash":"", "offset":0, "length":0 alongside an
// anchor, and rejecting those only produces a retry loop that fails the same
// way. A non-zero value is a genuine second addressing mode and still errors.
//
// A hash that merely repeats the anchor's own hash part ("18#931072d3" with
// "hash":"931072d3") is also ignored: models copy the anchor's hash into the
// byte-address field, it carries no second address, and rejecting it only
// makes them retry the identical call.
func hasByteAddressFields(h applyHashlineHunk) bool {
	hash := h.Hash
	if _, anchorHash, ok := strings.Cut(h.LineAnchor, "#"); ok && hash == anchorHash {
		hash = ""
	}
	return h.Offset != 0 || h.Length != 0 || hash != "" || h.Old != ""
}
func formatHashlineApplyError(err error) error {
	var applyErr *hashline.ApplyError
	if !errors.As(err, &applyErr) {
		return fmt.Errorf("apply_hashline: %w", err)
	}
	switch applyErr.Kind {
	case hashline.ErrStaleAnchor, hashline.ErrAmbiguousAnchor:
		return fmt.Errorf("apply_hashline: %w; call read_file for the suggested range, copy the current text and hashline receipt, then retry", applyErr)
	case hashline.ErrHashMismatch:
		return fmt.Errorf("apply_hashline: %w; call read_file(anchors=true) fresh and use the old text and hash from that same read", applyErr)
	case hashline.ErrInvalidHash:
		return fmt.Errorf("apply_hashline: %w; use exactly %d lowercase hexadecimal characters from a fresh hashline receipt", applyErr, hashline.HashHexLength)
	case hashline.ErrConcurrentWrite:
		return fmt.Errorf("apply_hashline: %w; the file changed while the edit was being prepared — re-read it and retry", applyErr)
	case hashline.ErrFileTooLarge:
		return fmt.Errorf("apply_hashline: %w; use run_bash with sed/awk for a targeted change, or split it into a smaller edit", applyErr)
	}
	return fmt.Errorf("apply_hashline: %w", applyErr)
}
