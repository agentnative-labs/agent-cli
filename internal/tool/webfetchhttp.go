package tool

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"net/url"
	"slices"
	"strings"
)

const (
	fetchMaxRedirects = 10
	fetchUserAgent    = "agent-cli webfetch"
	fetchAccept       = "text/html,application/xhtml+xml;q=0.9,text/plain;q=0.8,*/*;q=0.1"
	headerUserAgent   = "User-Agent"
	headerAccept      = "Accept"

	mimeHTML      = "text/html"
	mimeXHTML     = "application/xhtml+xml"
	mimeTextGroup = "text/"
	suffixJSON    = "+json"
	suffixXML     = "+xml"
	paramCharset  = "charset"

	refusedType = "%s is %s, not text; download it with another tool, such as curl through bash"
)

// browserRetryStatuses are refusals that bot checks commonly answer with and a browser may pass.
var browserRetryStatuses = []int{http.StatusUnauthorized, http.StatusForbidden, http.StatusTooManyRequests, http.StatusServiceUnavailable}

// textTypes are the non-text/* media types returned as they are.
var textTypes = []string{
	"application/json", "application/xml", "application/javascript", "application/ecmascript",
	"application/x-javascript", "application/yaml", "application/x-yaml", "application/toml", "application/x-ndjson",
}

// plainCharsets are shown correctly without conversion; any other declared charset gets a note.
var plainCharsets = []string{"utf-8", "us-ascii"}

var errTooManyRedirects = fmt.Errorf("stopped after %d redirects", fetchMaxRedirects)

// fetchClient follows redirects: unlike the image tool it sends no secret header that could leak.
var fetchClient = &http.Client{
	CheckRedirect: func(_ *http.Request, via []*http.Request) error {
		if len(via) > fetchMaxRedirects {
			return errTooManyRedirects
		}
		return nil
	},
}

// get does the plain request. A non-2xx status is a page like any other; only a transport
// failure is an error.
func (t WebFetch) get(ctx context.Context, u *url.URL) (page, error) {
	timeout := cmp.Or(t.Timeout, DefaultFetchTimeout)
	reqCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, u.String(), nil)
	if err != nil {
		return page{}, err
	}
	req.Header.Set(headerUserAgent, fetchUserAgent)
	req.Header.Set(headerAccept, fetchAccept)
	resp, err := fetchClient.Do(req)
	if err == nil {
		defer func() { _ = resp.Body.Close() }()
	}
	var body []byte
	if err == nil {
		body, err = io.ReadAll(io.LimitReader(resp.Body, int64(t.bodyLimit())+1))
	}
	switch {
	case err == nil:
	case ctx.Err() != nil:
		return page{}, ctx.Err()
	case errors.Is(reqCtx.Err(), context.DeadlineExceeded):
		return page{}, fmt.Errorf("timed out after %s", timeout)
	default:
		return page{}, err
	}
	p := page{url: resp.Request.URL.Redacted(), status: resp.StatusCode, via: viaHTTP, size: len(body)}
	if len(body) > t.bodyLimit() {
		body, p.truncated = body[:t.bodyLimit()], true
	}
	p.contentType, p.charset = mediaType(resp.Header.Get(headerContentType), body)
	switch {
	case p.contentType == mimeHTML || p.contentType == mimeXHTML:
		p.html = true
		text, cut := htmlToText(string(body), withoutUserinfo(resp.Request.URL), t.bodyLimit())
		p.text, p.textCut = cleanText(text), cut
	case isTextType(p.contentType):
		p.text = cleanText(string(body))
	default:
		p.refused = fmt.Sprintf(refusedType, p.url, p.contentType)
	}
	return p, nil
}

// mediaType is the declared media type and charset, or the sniffed type when the server declares none.
func mediaType(header string, body []byte) (string, string) {
	if t, params, err := mime.ParseMediaType(header); err == nil {
		return strings.ToLower(t), params[paramCharset]
	}
	t, _, _ := mime.ParseMediaType(http.DetectContentType(body))
	return t, ""
}

func isTextType(t string) bool {
	return strings.HasPrefix(t, mimeTextGroup) || strings.HasSuffix(t, suffixJSON) || strings.HasSuffix(t, suffixXML) || slices.Contains(textTypes, t)
}
