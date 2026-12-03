package mcp

import (
	"errors"
	"fmt"
	"net/http"
	"os"
	"sort"
	"strings"
	"sync/atomic"
)

// UnsetEnvRefs returns the names of $VAR / ${VAR} references in s that are
// unset or empty in yottacode's process environment, in order of appearance and
// without duplicates. Used to warn before saving a header that would be sent
// empty.
func UnsetEnvRefs(s string) []string {
	var out []string
	seen := map[string]bool{}
	for _, name := range referencedVars(s) {
		if seen[name] {
			continue
		}
		seen[name] = true
		// Empty counts as unset: os.Expand yields "" for both, so the
		// header is sent empty either way.
		if os.Getenv(name) == "" {
			out = append(out, name)
		}
	}
	return out
}

// credentialHeaderHints are substrings (lower-case) of header names that
// normally carry a secret.
var credentialHeaderHints = []string{"authorization", "token", "key", "secret", "password", "cookie"}

// LiteralCredentialHeaders returns the names of headers that look like they
// carry a credential AND hold a literal value rather than a $VAR reference.
// Such a value is written to config.toml in plaintext, so callers warn the
// user and suggest an environment reference instead. Sorted for stable
// output.
func LiteralCredentialHeaders(headers map[string]string) []string {
	var out []string
	for name, value := range headers {
		lower := strings.ToLower(name)
		looksSecret := false
		for _, hint := range credentialHeaderHints {
			if strings.Contains(lower, hint) {
				looksSecret = true
				break
			}
		}
		if !looksSecret {
			continue
		}
		v := strings.TrimSpace(value)
		for _, scheme := range []string{"bearer ", "basic ", "token "} {
			if len(v) > len(scheme) && strings.EqualFold(v[:len(scheme)], scheme) {
				v = strings.TrimSpace(v[len(scheme):])
				break
			}
		}
		switch strings.ToLower(v) {
		case "bearer", "basic", "token":
			v = "" // scheme word with no credential after it
		}
		if v == "" || strings.Contains(v, "$") {
			continue
		}
		out = append(out, name)
	}
	sort.Strings(out)
	return out
}

// authStatusRecorder remembers the most recent 401/403 an MCP endpoint
// returned, so Start can replace the SDK's opaque handshake error with a
// message the user can act on.
type authStatusRecorder struct{ status atomic.Int32 }

func (r *authStatusRecorder) record(resp *http.Response) {
	if resp == nil {
		return
	}
	switch resp.StatusCode {
	case http.StatusUnauthorized, http.StatusForbidden, http.StatusBadRequest:
		// 400 is recorded too: some servers (GitHub's) answer a malformed
		// credential such as an empty "Bearer " with Bad Request. It is only
		// treated as a credential problem when a header variable was unset —
		// see credentialRejectedError.
		r.status.Store(int32(resp.StatusCode))
	}
}

// credentialRejectedError turns a failed connect into an actionable error
// when the server answered 401/403 to a static-header connection. It
// returns nil when the failure was something else (or OAuth, which has its
// own guidance pointing at /mcp auth), so callers fall back to the raw
// error. unsetVars are header $VARs that expanded to empty.
func credentialRejectedError(name string, status int, unsetVars []string, cause error) error {
	if status == 0 {
		return nil
	}
	// A 400 with every header variable set is a genuine bad request, not a
	// credential problem; leave the raw error alone.
	if status == http.StatusBadRequest && len(unsetVars) == 0 {
		return nil
	}
	hint := "check the header value or token"
	if len(unsetVars) > 0 {
		refs := make([]string, len(unsetVars))
		for i, v := range unsetVars {
			refs[i] = "$" + v
		}
		hint = fmt.Sprintf("%s is not set in yottacode's environment, so the header was sent empty — export it and restart yottacode", strings.Join(refs, ", "))
	}
	what := "credential"
	if status == http.StatusBadRequest {
		what = "request"
	}
	return &credentialRejectedErr{
		msg: fmt.Sprintf("mcp(%s): server rejected the %s (HTTP %d) — %s; after fixing it run /mcp restart %s [%v]",
			name, what, status, hint, name, cause),
		cause: cause,
	}
}

// credentialRejectedErr marks a failure that retrying cannot fix: the server
// understood the request and refused the credential.
type credentialRejectedErr struct {
	msg   string
	cause error
}

func (e *credentialRejectedErr) Error() string { return e.msg }
func (e *credentialRejectedErr) Unwrap() error { return e.cause }

// authRequiredError marks an OAuth server that needs an interactive
// `/mcp auth` sign-in; a background retry can never satisfy it.
type authRequiredError struct{ msg string }

func (e *authRequiredError) Error() string { return e.msg }

// IsPermanentFailure reports whether err is a connection failure that
// retrying cannot fix (a rejected credential or a missing OAuth sign-in), as
// opposed to a transient network or server error.
func IsPermanentFailure(err error) bool {
	var cred *credentialRejectedErr
	var auth *authRequiredError
	return errors.As(err, &cred) || errors.As(err, &auth)
}
