package main

import (
	"context"

	"github.com/yottadynamics/yottacode/internal/config"
	"github.com/yottadynamics/yottacode/internal/lsp"
)

// LSPDoctorResult is the command-line doctor snapshot for LSP Code
// feature. It stays independent of the session-owned LSP manager because doctor
// is a preflight command, not a chat session.
type LSPDoctorResult struct {
	Status    doctorStatus        `json:"status"`
	Enabled   bool                `json:"enabled"`
	Languages []LSPDoctorLanguage `json:"languages,omitempty"`
	Manager   LSPDoctorManager    `json:"manager"`
	Note      string              `json:"note,omitempty"`
	Error     string              `json:"error,omitempty"`
}

// LSPDoctorLanguage reports one supported language detected in the workspace.
type LSPDoctorLanguage struct {
	ID              string   `json:"id"`
	Name            string   `json:"name"`
	Files           int      `json:"files"`
	Command         []string `json:"command"`
	ServerAvailable bool     `json:"server_available"`
	InstallHint     string   `json:"install_hint,omitempty"`
	Probe           string   `json:"probe,omitempty"`
	Capabilities    string   `json:"capabilities,omitempty"`
	Override        bool     `json:"override"`
}

// LSPDoctorManager reports the default session manager settings. Doctor does
// not start chat-session servers, so runtime counters are always zero here.
type LSPDoctorManager struct {
	MaxServers int `json:"max_servers"`
}

func probeLSPDoctor(ctx context.Context, cfg config.Config) LSPDoctorResult {
	langs, err := lsp.DetectWorkspace(ctx, ".", 2000)
	if err != nil {
		return LSPDoctorResult{Status: doctorStatusIssue, Enabled: true, Error: err.Error()}
	}
	langs = lsp.ApplyOverridesToDetected(langs, cfg.LSP.Servers)
	out := LSPDoctorResult{Status: doctorStatusOK, Enabled: true, Manager: LSPDoctorManager{MaxServers: lsp.DefaultManagerMaxServers()}, Note: "readiness checks only; no servers started (use lsp_status to check initialization)"}
	for _, lang := range langs {
		probe := "missing"
		if lspDisabled(cfg.LSP.Disabled, lang.ID) {
			probe = "skipped: disabled"
		} else if lang.ServerAvailable {
			probe = "skipped: readiness only"
		}
		out.Languages = append(out.Languages, LSPDoctorLanguage{
			ID:              lang.ID,
			Name:            lang.Name,
			Files:           lang.FilesAvailable,
			Command:         append([]string(nil), lang.Command...),
			ServerAvailable: lang.ServerAvailable,
			InstallHint:     installHintIfMissing(lang),
			Probe:           probe,
			Override:        len(cfg.LSP.Servers[lang.ID]) > 0,
		})
		if probe == "missing" && out.Status == doctorStatusOK {
			out.Status = doctorStatusWarning
		}
	}
	if len(out.Languages) == 0 {
		out.Note = "enabled; no supported languages detected in this workspace"
	}
	return out
}

func installHintIfMissing(lang lsp.DetectedLanguage) string {
	if lang.ServerAvailable {
		return ""
	}
	return lang.InstallHint
}

func lspDisabled(disabled []string, id string) bool {
	for _, candidate := range disabled {
		if candidate == id {
			return true
		}
	}
	return false
}
