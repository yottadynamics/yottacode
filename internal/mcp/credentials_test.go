package mcp

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestLiteralCredentialHeaders(t *testing.T) {
	cases := []struct {
		name    string
		headers map[string]string
		want    []string
	}{
		{"literal bearer", map[string]string{"Authorization": "Bearer abc123"}, []string{"Authorization"}},
		{"env reference", map[string]string{"Authorization": "Bearer $GITHUB_TOKEN"}, nil},
		{"braced env reference", map[string]string{"X-API-Key": "${KEY}"}, nil},
		{"literal api key", map[string]string{"X-Api-Key": "sk-live-123"}, []string{"X-Api-Key"}},
		{"non-secret header", map[string]string{"X-Org": "acme"}, nil},
		{"empty bearer", map[string]string{"Authorization": "Bearer "}, nil},
		{"several sorted", map[string]string{"Z-Token": "z", "Authorization": "Basic dXNlcjpwdw=="}, []string{"Authorization", "Z-Token"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := LiteralCredentialHeaders(tc.headers)
			if strings.Join(got, ",") != strings.Join(tc.want, ",") {
				t.Errorf("got %v, want %v", got, tc.want)
			}
		})
	}
}

func TestUnsetEnvRefs(t *testing.T) {
	t.Setenv("YC_TEST_SET_VAR", "x")
	got := UnsetEnvRefs("Bearer $YC_TEST_SET_VAR $YC_TEST_UNSET_A ${YC_TEST_UNSET_B} $YC_TEST_UNSET_A")
	if strings.Join(got, ",") != "YC_TEST_UNSET_A,YC_TEST_UNSET_B" {
		t.Errorf("got %v, want the two unset names once each", got)
	}
}

// A server that rejects the credential must produce an actionable error that
// names the unset header variable, not the SDK's bare handshake error.
func TestHTTPClient_StartExplainsRejectedCredential(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		http.Error(w, "bad credentials", http.StatusUnauthorized)
	}))
	t.Cleanup(ts.Close)

	c := NewHTTPClient("gh", ts.URL, map[string]string{"Authorization": "Bearer $YC_TEST_UNSET_TOKEN"}, false, Policy{}, "", nil)
	t.Cleanup(func() { _ = c.Stop(context.Background()) })

	err := c.Start(context.Background())
	if err == nil {
		t.Fatal("Start should fail against a server that answers 401")
	}
	msg := err.Error()
	for _, want := range []string{"rejected the credential (HTTP 401)", "$YC_TEST_UNSET_TOKEN", "/mcp restart gh"} {
		if !strings.Contains(msg, want) {
			t.Errorf("error %q should contain %q", msg, want)
		}
	}
	if logs := strings.Join(c.LogTail(), "\n"); !strings.Contains(logs, "rejected the credential") {
		t.Errorf("log tail should record the explanation; got %q", logs)
	}
}

func TestHTTPClient_StartRejectedCredentialWithSetVariable(t *testing.T) {
	t.Setenv("YC_TEST_SET_TOKEN", "wrong")
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		http.Error(w, "nope", http.StatusForbidden)
	}))
	t.Cleanup(ts.Close)

	c := NewHTTPClient("gh", ts.URL, map[string]string{"Authorization": "Bearer $YC_TEST_SET_TOKEN"}, false, Policy{}, "", nil)
	t.Cleanup(func() { _ = c.Stop(context.Background()) })

	err := c.Start(context.Background())
	if err == nil || !strings.Contains(err.Error(), "HTTP 403") || !strings.Contains(err.Error(), "check the header value or token") {
		t.Fatalf("err = %v, want 403 with the generic hint", err)
	}
	if strings.Contains(err.Error(), "is not set") {
		t.Errorf("must not claim the variable is unset when it is set: %v", err)
	}
}

// Some servers (GitHub's) answer an empty "Bearer " with 400, not 401. With an
// unset header variable that must still be explained.
func TestHTTPClient_StartExplainsBadRequestFromUnsetVariable(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		http.Error(w, "bad request", http.StatusBadRequest)
	}))
	t.Cleanup(ts.Close)

	c := NewHTTPClient("gh", ts.URL, map[string]string{"Authorization": "Bearer $YC_TEST_UNSET_PAT"}, false, Policy{}, "", nil)
	t.Cleanup(func() { _ = c.Stop(context.Background()) })

	err := c.Start(context.Background())
	if err == nil {
		t.Fatal("Start should fail")
	}
	for _, want := range []string{"rejected the request (HTTP 400)", "$YC_TEST_UNSET_PAT", "/mcp restart gh"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("error %q should contain %q", err, want)
		}
	}
	if !IsPermanentFailure(err) {
		t.Error("an unset variable cannot heal by retrying")
	}
}

// A 400 with every variable set is a genuine bad request, not a credential
// problem, so the raw error is kept.
func TestHTTPClient_StartBadRequestWithSetVariableKeepsRawError(t *testing.T) {
	t.Setenv("YC_TEST_SET_PAT", "x")
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		http.Error(w, "bad request", http.StatusBadRequest)
	}))
	t.Cleanup(ts.Close)

	c := NewHTTPClient("gh", ts.URL, map[string]string{"Authorization": "Bearer $YC_TEST_SET_PAT"}, false, Policy{}, "", nil)
	t.Cleanup(func() { _ = c.Stop(context.Background()) })

	err := c.Start(context.Background())
	if err == nil || strings.Contains(err.Error(), "rejected the") {
		t.Fatalf("err = %v, want the raw connect error", err)
	}
}

// Failures that are not authentication keep the raw error.
func TestHTTPClient_StartNonAuthFailureKeepsRawError(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		http.Error(w, "boom", http.StatusInternalServerError)
	}))
	t.Cleanup(ts.Close)

	c := NewHTTPClient("x", ts.URL, nil, false, Policy{}, "", nil)
	t.Cleanup(func() { _ = c.Stop(context.Background()) })

	err := c.Start(context.Background())
	if err == nil || strings.Contains(err.Error(), "rejected the credential") {
		t.Fatalf("err = %v, want the raw connect error", err)
	}
}
