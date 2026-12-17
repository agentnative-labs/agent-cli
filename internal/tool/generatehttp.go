package tool

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"unicode"
)

const (
	imagesPath = "/images"
	imageCount = 1
	// imageErrorBodyLimit keeps a provider's error page from flooding the tool result.
	imageErrorBodyLimit = 300
	// imageSecretReadMax bounds how far past the limit an error body is read so a secret straddling the cut still matches.
	imageSecretReadMax = 4096
	// minRedactLen spares short header values such as "1": they are no secret and would mangle messages.
	minRedactLen       = 8
	imageMaxResponse   = 64 * mebibyte
	inputReferenceType = "image_url"

	headerContentType   = "Content-Type"
	headerAuthorization = "Authorization"
	contentTypeJSON     = "application/json"
	bearerPrefix        = "Bearer "
	truncatedMark       = "..."
	redacted            = "[redacted]"
)

// errInvalidBaseURL stands in for the *url.Error of a malformed base_url, which quotes the raw URL with its credentials.
// It repeats llm.ErrInvalidBaseURL because tool does not import llm.
var errInvalidBaseURL = errors.New("base_url is not a valid URL")

// imageClient refuses redirects: provider headers can hold secrets and must not follow to another host.
var imageClient = &http.Client{
	CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
}

type imageRequest struct {
	Model           string           `json:"model"`
	Prompt          string           `json:"prompt"`
	N               int              `json:"n"`
	AspectRatio     string           `json:"aspect_ratio,omitempty"`
	InputReferences []inputReference `json:"input_references,omitempty"`
}

type inputReference struct {
	Type     string   `json:"type"`
	ImageURL imageURL `json:"image_url"`
}

type imageURL struct {
	URL string `json:"url"`
}

type imageResponse struct {
	Data  []imageEntry `json:"data"`
	Usage struct {
		Cost float64 `json:"cost"`
	} `json:"usage"`
	Error json.RawMessage `json:"error"`
}

type imageEntry struct {
	B64JSON string `json:"b64_json"`
}

// firstImage is the first entry's base64 data, or "" when there is none.
func (r imageResponse) firstImage() string {
	if len(r.Data) == 0 {
		return ""
	}
	return r.Data[0].B64JSON
}

// post sends one images request. Errors carry the status and a cut, cleaned body, never request headers,
// and every secret (key and header values) is redacted from them.
func (t Generate) post(ctx context.Context, key string, body imageRequest) (imageResponse, error) {
	var headers map[string]string
	if t.Headers != nil {
		headers = t.Headers()
	}
	secrets := secretValues(key, headers)
	out, err := t.send(ctx, key, headers, secrets, body)
	if err != nil {
		return imageResponse{}, errors.New(redact(err.Error(), secrets))
	}
	return out, nil
}

func (t Generate) send(ctx context.Context, key string, headers map[string]string, secrets []string, body imageRequest) (imageResponse, error) {
	payload, err := json.Marshal(body)
	if err != nil {
		return imageResponse{}, err
	}
	ctx, cancel := context.WithTimeout(ctx, cmp.Or(t.Timeout, DefaultImageTimeout))
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, strings.TrimRight(t.BaseURL, "/")+imagesPath, bytes.NewReader(payload))
	if err != nil {
		return imageResponse{}, errInvalidBaseURL
	}
	req.Header.Set(headerContentType, contentTypeJSON)
	if key != "" {
		req.Header.Set(headerAuthorization, bearerPrefix+key)
	}
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	resp, err := imageClient.Do(req)
	if err != nil {
		// url.Error quotes the whole request URL, credentials included; only the reason is kept.
		var ue *url.Error
		if errors.As(err, &ue) {
			err = ue.Err
		}
		return imageResponse{}, err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		head, _ := io.ReadAll(io.LimitReader(resp.Body, errorReadLimit(secrets)))
		return imageResponse{}, fmt.Errorf("image provider returned HTTP %d: %s", resp.StatusCode, errorBody(head, secrets))
	}
	return readImageResponse(resp.Body, cmp.Or(t.MaxResponse, imageMaxResponse), secrets)
}

func readImageResponse(r io.Reader, limit int, secrets []string) (imageResponse, error) {
	data, err := io.ReadAll(io.LimitReader(r, int64(limit)+1))
	if err != nil {
		return imageResponse{}, fmt.Errorf("read image response: %w", err)
	}
	if len(data) > limit {
		return imageResponse{}, fmt.Errorf("image response exceeds %d bytes", limit)
	}
	var out imageResponse
	if err := json.Unmarshal(data, &out); err != nil {
		return imageResponse{}, fmt.Errorf("invalid image response: %w", err)
	}
	if out.firstImage() == "" {
		if msg := providerError(out.Error); msg != "" {
			return imageResponse{}, fmt.Errorf("image provider returned an error: %s", errorBody([]byte(msg), secrets))
		}
	}
	return out, nil
}

// providerError accepts both {"message": "..."} and a plain string.
func providerError(raw json.RawMessage) string {
	var text string
	if json.Unmarshal(raw, &text) == nil {
		return text
	}
	var obj struct {
		Message string `json:"message"`
	}
	if json.Unmarshal(raw, &obj) == nil {
		return obj.Message
	}
	return ""
}

// secretValues lists the key and every header value long enough to be a secret, longest first so a
// secret that contains another is replaced whole.
func secretValues(key string, headers map[string]string) []string {
	var out []string
	if key != "" {
		out = append(out, key)
	}
	for _, v := range headers {
		if len(v) >= minRedactLen {
			out = append(out, v)
		}
	}
	slices.SortFunc(out, func(a, b string) int { return cmp.Compare(len(b), len(a)) })
	return out
}

func redact(s string, secrets []string) string {
	for _, v := range secrets {
		s = strings.ReplaceAll(s, v, redacted)
	}
	return s
}

// errorReadLimit reads enough past imageErrorBodyLimit that a secret starting before the cut is read whole.
func errorReadLimit(secrets []string) int64 {
	longest := 0
	for _, s := range secrets {
		longest = max(longest, len(s))
	}
	return int64(imageErrorBodyLimit + min(longest, imageSecretReadMax) + 1)
}

// errorBody redacts b before cutting it to imageErrorBodyLimit, so no secret prefix survives the cut,
// and drops control characters, which could break the display of the result.
func errorBody(b []byte, secrets []string) string {
	s := redact(string(b), secrets)
	cut := len(s) > imageErrorBodyLimit || int64(len(b)) >= errorReadLimit(secrets)
	s = strings.ToValidUTF8(s[:min(len(s), imageErrorBodyLimit)], "")
	s = strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return -1
		}
		return r
	}, s)
	if cut {
		s += truncatedMark
	}
	return s
}
