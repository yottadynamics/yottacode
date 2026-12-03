package config

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/BurntSushi/toml"
)

// LoadSkillPreferences reads only the skill settings. Other sections may
// contain settings from a newer version, which must not block skill management.
func LoadSkillPreferences() (SkillsConfig, error) {
	path, err := DefaultPath()
	if err != nil {
		return SkillsConfig{}, err
	}
	_, _, _, prefs, err := readSkillPreferences(path)
	return prefs, err
}

// EditSkillPreferences merges a change into the latest user config without
// filling defaults or discarding unrelated, unrecognized settings. The callback
// runs under the config writer lock and must not call another config writer.
func EditSkillPreferences(edit func(*SkillsConfig)) error {
	path, err := DefaultPath()
	if err != nil {
		return err
	}
	if err := withConfigLock(path, func() error { return editSkillPreferences(path, edit) }); err != nil {
		return fmt.Errorf("config: update skills in %s: %w", path, err)
	}
	return nil
}

func readConfigDocument(path string) (map[string]any, os.FileMode, error) {
	doc := make(map[string]any)
	// Do not follow a checkout-controlled config or .yottacode symlink.
	if err := checkConfigDir(filepath.Dir(path)); err != nil {
		return nil, 0, err
	}
	f, info, err := openConfigFile(path, os.O_RDONLY, 0)
	if err != nil {
		return nil, 0, err
	}
	defer f.Close()
	if _, err := toml.NewDecoder(f).Decode(&doc); err != nil {
		return nil, 0, err
	}
	return doc, info.Mode().Perm(), nil
}

func readSkillPreferences(path string) (doc, table map[string]any, mode os.FileMode, prefs SkillsConfig, err error) {
	doc, mode, err = readConfigDocument(path)
	if errors.Is(err, os.ErrNotExist) {
		doc, mode, err = make(map[string]any), 0o600, nil
	}
	if err != nil {
		return nil, nil, 0, prefs, err
	}
	key, err := skillConfigKey(doc, "skills")
	if err != nil {
		return nil, nil, 0, prefs, err
	}
	table = make(map[string]any)
	if value, exists := doc[key]; exists {
		var ok bool
		table, ok = value.(map[string]any)
		if !ok {
			return nil, nil, 0, prefs, errors.New("skills must be a table")
		}
	}
	for _, field := range []string{"default_on", "approvals"} {
		if _, err := skillConfigKey(table, field); err != nil {
			return nil, nil, 0, prefs, err
		}
	}
	// Decode just the known settings with the same type rules as Load.
	body, err := toml.Marshal(table)
	if err != nil {
		return nil, nil, 0, prefs, err
	}
	_, err = toml.Decode(string(body), &prefs)
	return doc, table, mode, prefs, err
}

func editSkillPreferences(path string, edit func(*SkillsConfig)) error {
	doc, table, mode, before, err := readSkillPreferences(path)
	if err != nil {
		return err
	}
	after := SkillsConfig{DefaultOn: slices.Clone(before.DefaultOn), Approvals: slices.Clone(before.Approvals)}
	edit(&after)
	if slices.Equal(before.DefaultOn, after.DefaultOn) && slices.Equal(before.Approvals, after.Approvals) {
		return nil
	}
	skillsKey, _ := skillConfigKey(doc, "skills")
	if !slices.Equal(before.DefaultOn, after.DefaultOn) {
		key, _ := skillConfigKey(table, "default_on")
		table[key] = after.DefaultOn
	}
	if !slices.Equal(before.Approvals, after.Approvals) {
		key, _ := skillConfigKey(table, "approvals")
		rows := make([]map[string]any, 0, len(after.Approvals))
		var previous []map[string]any
		switch values := table[key].(type) {
		case []map[string]any:
			previous = values
		case []any:
			for _, value := range values {
				if row, ok := value.(map[string]any); ok {
					previous = append(previous, row)
				}
			}
		}
		for _, approval := range after.Approvals {
			old := slices.Index(before.Approvals, approval)
			if old >= 0 && old < len(previous) {
				rows = append(rows, previous[old])
				continue
			}
			row := map[string]any{"name": approval.Name, "scope": approval.Scope}
			if approval.Project != "" {
				row["project"] = approval.Project
			}
			if approval.Digest != "" {
				row["digest"] = approval.Digest
			}
			rows = append(rows, row)
		}
		table[key] = rows
	}
	doc[skillsKey] = table

	body, err := encodeConfigDocument(doc)
	if err != nil {
		return err
	}
	return writeConfigFile(path, body, mode)
}

// appendSkillPreferences carries the live table (including unknown fields and
// original spelling) into a replacement body rendered without skills.
func appendSkillPreferences(body []byte, doc map[string]any) ([]byte, error) {
	key, err := skillConfigKey(doc, "skills")
	if err != nil {
		return nil, err
	}
	value, exists := doc[key]
	if !exists {
		return body, nil
	}
	table, ok := value.(map[string]any)
	if !ok {
		return nil, errors.New("skills must be a table")
	}
	encoded, err := encodeConfigDocument(map[string]any{key: table})
	if err != nil {
		return nil, err
	}
	if len(body) > 0 && body[len(body)-1] != '\n' {
		body = append(body, '\n')
	}
	return append(body, encoded...), nil
}

func encodeConfigDocument(doc map[string]any) ([]byte, error) {
	keepInlineArrays(doc)
	var body bytes.Buffer
	enc := toml.NewEncoder(&body)
	enc.Indent = ""
	if err := enc.Encode(doc); err != nil {
		return nil, err
	}
	return body.Bytes(), nil
}

// Match the typed TOML loader's case-insensitive field lookup while keeping
// the spelling on disk. Refuse ambiguous aliases instead of editing one at random.
func skillConfigKey(table map[string]any, key string) (string, error) {
	var match string
	for k := range table {
		if strings.EqualFold(k, key) {
			if match != "" {
				return "", fmt.Errorf("multiple spellings of %s", key)
			}
			match = k
		}
	}
	if match == "" {
		return key, nil
	}
	return match, nil
}

// BurntSushi decodes arrays of inline tables as []any and [[tables]] as
// []map[string]any, but normally encodes both as [[tables]]. Keep the original
// array form so generic readers still see the same value types after an edit.
func keepInlineArrays(table map[string]any) {
	for key, value := range table {
		switch v := value.(type) {
		case map[string]any:
			keepInlineArrays(v)
		case []map[string]any:
			for _, item := range v {
				keepInlineArrays(item)
			}
		case []any:
			if len(v) > 0 && slices.IndexFunc(v, func(item any) bool {
				_, isTable := item.(map[string]any)
				return !isTable
			}) == -1 {
				table[key] = inlineTableArray(v)
			}
		}
	}
}

type inlineTableArray []any

func (a inlineTableArray) MarshalTOML() ([]byte, error) {
	// An extra array level forces the encoder to use inline table syntax.
	const prefix = "value = ["
	const suffix = "]\n"
	body, err := toml.Marshal(map[string]any{"value": [][]any{a}})
	if err != nil {
		return nil, err
	}
	body, ok := bytes.CutPrefix(body, []byte(prefix))
	if !ok {
		return nil, errors.New("unexpected TOML encoding of inline table array")
	}
	body, ok = bytes.CutSuffix(body, []byte(suffix))
	if !ok {
		return nil, errors.New("unexpected TOML encoding of inline table array")
	}
	return body, nil
}
