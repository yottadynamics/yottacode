package catalog

import "fmt"

// IsAccountDiscoveredKind reports whether the account cache, not TOML,
// determines which models are selectable.
func IsAccountDiscoveredKind(kind string) bool {
	return kind == "openai-auth" || kind == "copilot"
}

// ValidateAccountModel checks the current cached allow-list before a selection
// takes effect, including when the picker was opened before a cache refresh.
// The caller must pass an account-discovered provider kind.
func ValidateAccountModel(kind, modelID string) error {
	for _, entry := range Curated(kind) {
		if entry.ID == modelID && !entry.Disabled {
			return nil
		}
	}
	refresh := "yottacode openai-auth login"
	if kind == "copilot" {
		refresh = "yottacode copilot-auth models"
	}
	return fmt.Errorf("model %q is not available in the %s account catalog; refresh it with `%s`", modelID, kind, refresh)
}
