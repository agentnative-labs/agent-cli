package llm

import (
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
)

// maxRedirects matches the net/http default for redirects that stay on the original host.
const maxRedirects = 10

// ErrCrossHostRedirect marks a redirect refused because its target is another host or scheme.
var ErrCrossHostRedirect = errors.New("redirect to another host refused")

// ErrInvalidBaseURL replaces the *url.Error of a malformed base_url, whose text would quote the raw URL with its credentials.
var ErrInvalidBaseURL = errors.New("base_url is not a valid URL")

// RefuseCrossHostRedirect is an http.Client CheckRedirect. Go forwards custom headers
// (a provider's X-Api-Key) on a redirect to another host, so only same host and scheme
// redirects are followed. The error names the target host, never its path or query.
func RefuseCrossHostRedirect(req *http.Request, via []*http.Request) error {
	if len(via) >= maxRedirects {
		return fmt.Errorf("stopped after %d redirects", maxRedirects)
	}
	first := via[0].URL
	if req.URL.Scheme != first.Scheme || !strings.EqualFold(req.URL.Host, first.Host) {
		return fmt.Errorf("%w: %s", ErrCrossHostRedirect, req.URL.Host)
	}
	return nil
}

// WithoutURL drops the *url.Error wrapper, whose text quotes the whole request URL
// and so any credential in the user info or query of a base_url.
func WithoutURL(err error) error {
	var ue *url.Error
	if errors.As(err, &ue) {
		return ue.Err
	}
	return err
}
