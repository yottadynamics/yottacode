package skills

import (
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strings"
)

func effectivePort(u *url.URL) string {
	if p := u.Port(); p != "" {
		return p
	}
	if u.Scheme == "https" {
		return "443"
	}
	return "80"
}

func sameOrigin(a, b *url.URL) bool {
	return a.Scheme == b.Scheme && strings.EqualFold(a.Hostname(), b.Hostname()) && effectivePort(a) == effectivePort(b)
}

var githubTokenOrigin = url.URL{Scheme: "https", Host: "api.github.com"}

const maxSkillDownload = 5 << 20

// httpGet attaches the GitHub token only for the public HTTPS API origin.
// Redirects may change paths, but never origins (including downgrades), and
// cannot introduce URL credentials. Don't rely on net/http's more permissive
// header forwarding to subdomains. Clone the caller's client, not its transport.
func httpGet(client *http.Client, target, accept string) ([]byte, error) {
	req, err := http.NewRequest(http.MethodGet, target, nil)
	if err != nil || req.URL.Hostname() == "" || (req.URL.Scheme != "http" && req.URL.Scheme != "https") {
		return nil, errors.New("invalid skill download URL")
	}
	if req.URL.Scheme != "https" && (req.URL.User != nil || req.URL.RawQuery != "") {
		return nil, errors.New("skill download URL credentials require HTTPS")
	}
	req.Header.Set("Accept", accept)
	req.Header.Set("User-Agent", "yottacode-skills")
	if tok := strings.TrimSpace(os.Getenv("GITHUB_TOKEN")); tok != "" && req.URL.User == nil && sameOrigin(req.URL, &githubTokenOrigin) {
		req.Header.Set("Authorization", "Bearer "+tok)
	}
	origin := *req.URL
	auth := req.Header.Get("Authorization")
	guarded := *client
	guarded.Jar = nil
	guarded.CheckRedirect = func(next *http.Request, via []*http.Request) error {
		validate := func() error {
			if len(via) >= 10 {
				return errors.New("too many skill download redirects")
			}
			if !sameOrigin(next.URL, &origin) || (next.Host != "" && !strings.EqualFold(next.Host, next.URL.Host)) {
				return errors.New("skill download redirect changed origin")
			}
			if next.URL.User != nil || (next.URL.Scheme != "https" && next.URL.RawQuery != "") {
				return errors.New("skill download redirect contains disallowed URL credentials")
			}
			return nil
		}
		if err := validate(); err != nil {
			return err
		}
		if client.CheckRedirect != nil {
			if err := client.CheckRedirect(next, via); err != nil {
				return err
			}
			if err := validate(); err != nil {
				return err
			}
		}
		// Don't echo signed URLs in Referer, or let redirect hook changes
		// introduce credentials. Basic credentials are not forwarded.
		next.Header.Del("Referer")
		next.Header.Del("Cookie")
		next.Header.Del("Proxy-Authorization")
		next.Header.Del("Authorization")
		if auth != "" {
			next.Header.Set("Authorization", auth)
		}
		return nil
	}
	resp, err := guarded.Do(req)
	if err != nil {
		// url.Error formats the complete (possibly signed) URL.
		var uerr *url.Error
		if errors.As(err, &uerr) {
			err = uerr.Err
		}
		return nil, fmt.Errorf("skill download failed: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("skill download returned HTTP %d", resp.StatusCode)
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxSkillDownload+1))
	if len(data) > maxSkillDownload {
		return nil, errors.New("skill download exceeds size limit")
	}
	return data, err
}
