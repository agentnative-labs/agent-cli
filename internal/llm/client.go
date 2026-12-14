package llm

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/rand/v2"
	"net/http"
	"strconv"
	"strings"
	"time"
)

const (
	maxAttempts      = 3
	baseBackoff      = 500 * time.Millisecond
	maxRetryAfter    = 60 * time.Second
	maxErrorBodySize = 1024
	idleConnsPerHost = 32
)

var (
	ErrIdleTimeout = errors.New("provider stream idle timeout: no data received")
	ErrTruncated   = errors.New("provider stream ended before completion")
)

// One transport for the whole process so parallel agents share connections.
var sharedTransport = func() *http.Transport {
	t := http.DefaultTransport.(*http.Transport).Clone()
	t.MaxIdleConnsPerHost = idleConnsPerHost
	return t
}()

type Client struct {
	http        *http.Client
	baseBackoff time.Duration
}

// NewClient has no overall timeout because streams are long; callers bound
// requests with the context and Request.IdleTimeout.
func NewClient() *Client {
	return &Client{http: &http.Client{Transport: sharedTransport}, baseBackoff: baseBackoff}
}

type apiRequest struct {
	Model           string        `json:"model"`
	Messages        any           `json:"messages"`
	Tools           []ToolDef     `json:"tools,omitempty"`
	Stream          bool          `json:"stream"`
	StreamOptions   streamOptions `json:"stream_options"`
	ReasoningEffort string        `json:"reasoning_effort,omitempty"`
}

type streamOptions struct {
	IncludeUsage bool `json:"include_usage"`
}

type retryPolicy struct {
	retry bool
	after time.Duration
}

// Stream sends one streaming completion request. Retries happen only before any
// response byte reached onDelta.
func (c *Client) Stream(ctx context.Context, req Request, onDelta func(Delta)) (Response, error) {
	body, err := json.Marshal(apiRequest{
		Model:           req.Model,
		Messages:        wireMessages(req.Messages),
		Tools:           req.Tools,
		Stream:          true,
		StreamOptions:   streamOptions{IncludeUsage: true},
		ReasoningEffort: req.Effort,
	})
	if err != nil {
		return Response{}, fmt.Errorf("encode request: %w", err)
	}
	var lastErr error
	for attempt := 1; attempt <= maxAttempts; attempt++ {
		resp, policy, err := c.attempt(ctx, req, body, onDelta)
		if err == nil {
			return resp, nil
		}
		if !policy.retry || attempt == maxAttempts {
			return Response{}, err
		}
		if policy.after > maxRetryAfter {
			return Response{}, fmt.Errorf("%w (the provider asked to retry after %s, more than the %s this client waits)", err, policy.after, maxRetryAfter)
		}
		lastErr = err
		if err := sleep(ctx, c.backoff(attempt, policy.after)); err != nil {
			return Response{}, err
		}
	}
	return Response{}, lastErr
}

func (c *Client) attempt(ctx context.Context, req Request, body []byte, onDelta func(Delta)) (Response, retryPolicy, error) {
	parent := ctx
	ctx, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)
	activity := func() {}
	if req.IdleTimeout > 0 {
		timer := time.AfterFunc(req.IdleTimeout, func() { cancel(ErrIdleTimeout) })
		defer timer.Stop()
		activity = func() { timer.Reset(req.IdleTimeout) }
	}

	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, strings.TrimRight(req.Endpoint.BaseURL, "/")+"/chat/completions", bytes.NewReader(body))
	if err != nil {
		return Response{}, retryPolicy{}, fmt.Errorf("build request: %w", err)
	}
	httpReq.Header.Set("Content-Type", "application/json")
	httpReq.Header.Set("Accept", "text/event-stream")
	if req.Endpoint.APIKey != "" {
		httpReq.Header.Set("Authorization", "Bearer "+req.Endpoint.APIKey)
	}
	for k, v := range req.Endpoint.Headers {
		httpReq.Header.Set(k, v)
	}

	res, err := c.http.Do(httpReq)
	if err != nil {
		if cause := failureCause(ctx, parent); cause != nil {
			return Response{}, retryPolicy{}, cause
		}
		return Response{}, retryPolicy{retry: true}, fmt.Errorf("provider request failed: %w", err)
	}
	defer func() { _ = res.Body.Close() }()

	if res.StatusCode != http.StatusOK {
		snippet, _ := io.ReadAll(io.LimitReader(res.Body, maxErrorBodySize))
		err := fmt.Errorf("provider returned HTTP %d: %s", res.StatusCode, strings.TrimSpace(string(snippet)))
		retry := res.StatusCode == http.StatusTooManyRequests || res.StatusCode >= http.StatusInternalServerError
		return Response{}, retryPolicy{retry: retry, after: parseRetryAfter(res.Header.Get("Retry-After"))}, err
	}

	r := &activityReader{r: res.Body, onRead: activity, onFirst: func() { onDelta(Delta{Kind: DeltaFirstByte}) }}
	resp, err := parseStream(bufio.NewReader(r), onDelta)
	if err != nil {
		if cause := failureCause(ctx, parent); cause != nil {
			return Response{}, retryPolicy{}, cause
		}
		return Response{}, retryPolicy{retry: !r.started}, err
	}
	return resp, retryPolicy{}, nil
}

// failureCause maps a failed request to the caller's cancellation or the idle timeout.
func failureCause(ctx, parent context.Context) error {
	if err := parent.Err(); err != nil {
		return err
	}
	if cause := context.Cause(ctx); errors.Is(cause, ErrIdleTimeout) {
		return ErrIdleTimeout
	}
	return nil
}

type activityReader struct {
	r       io.Reader
	onRead  func()
	onFirst func()
	started bool
}

func (a *activityReader) Read(p []byte) (int, error) {
	n, err := a.r.Read(p)
	if n > 0 {
		a.onRead()
		if !a.started {
			a.started = true
			a.onFirst()
		}
	}
	return n, err
}

func (c *Client) backoff(attempt int, retryAfter time.Duration) time.Duration {
	if retryAfter > 0 {
		return retryAfter
	}
	d := c.baseBackoff << (attempt - 1)
	return d + rand.N(d/2+1)
}

func parseRetryAfter(v string) time.Duration {
	if v == "" {
		return 0
	}
	if secs, err := strconv.Atoi(v); err == nil && secs > 0 {
		return time.Duration(secs) * time.Second
	}
	if t, err := http.ParseTime(v); err == nil {
		return time.Until(t)
	}
	return 0
}

func sleep(ctx context.Context, d time.Duration) error {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}
