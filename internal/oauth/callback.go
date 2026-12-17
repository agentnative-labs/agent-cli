package oauth

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"sync"
	"time"
)

const (
	loopbackHost = "127.0.0.1"

	// ParamState, ParamError and ParamErrorDescription are the standard callback parameters (RFC 6749 4.1.2).
	ParamState            = "state"
	ParamError            = "error"
	ParamErrorDescription = "error_description"

	shutdownTimeout = 2 * time.Second
	headerTimeout   = 10 * time.Second

	pageSignedIn = "<!doctype html><meta charset=utf-8><title>Signed in</title><p>Signed in. You can close this tab.</p>\n"
	pageFailed   = "<!doctype html><meta charset=utf-8><title>Sign-in failed</title><p>Sign-in failed. You can close this tab and return to the terminal.</p>\n"
	pageBadState = "unexpected sign-in response\n"
)

// ErrCallbackTimeout means the browser never came back within the caller's time limit.
var ErrCallbackTimeout = errors.New("no sign-in response from the browser in time")

// AuthError is an error the authorization server sent to the callback.
type AuthError struct {
	Code, Description string
}

func (e *AuthError) Error() string {
	if e.Description == "" {
		return "sign-in refused: " + e.Code
	}
	return "sign-in refused: " + e.Code + ": " + e.Description
}

type callbackResult struct {
	values url.Values
	err    error
}

// Callback is a one-shot loopback HTTP server for the authorization redirect.
type Callback struct {
	srv    *http.Server
	ln     net.Listener
	path   string
	state  string
	once   sync.Once
	result chan callbackResult
}

// Listen starts serving path on 127.0.0.1 at a free port; only a request carrying state is accepted.
func Listen(path, state string) (*Callback, error) {
	ln, err := net.Listen("tcp", net.JoinHostPort(loopbackHost, "0"))
	if err != nil {
		return nil, fmt.Errorf("start the sign-in callback: %w", err)
	}
	c := &Callback{ln: ln, path: path, state: state, result: make(chan callbackResult, 1)}
	c.srv = &http.Server{Handler: http.HandlerFunc(c.serve), ReadHeaderTimeout: headerTimeout}
	go func() { _ = c.srv.Serve(ln) }()
	return c, nil
}

// RedirectURI is the address the authorization server sends the browser back to.
func (c *Callback) RedirectURI() string {
	port := c.ln.Addr().(*net.TCPAddr).Port
	return "http://" + net.JoinHostPort(loopbackHost, strconv.Itoa(port)) + c.path
}

// Addr is the listening address.
func (c *Callback) Addr() net.Addr { return c.ln.Addr() }

func (c *Callback) serve(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path != c.path {
		http.NotFound(w, r)
		return
	}
	if r.Method != http.MethodGet {
		w.Header().Set("Allow", http.MethodGet)
		http.Error(w, http.StatusText(http.StatusMethodNotAllowed), http.StatusMethodNotAllowed)
		return
	}
	q := r.URL.Query()
	// An error ends the sign-in whatever its state: a forged one can only cancel it.
	if code := q.Get(ParamError); code != "" {
		writePage(w, http.StatusOK, pageFailed)
		c.finish(callbackResult{err: &AuthError{Code: Clean(code), Description: Clean(q.Get(ParamErrorDescription))}})
		return
	}
	if q.Get(ParamState) != c.state {
		http.Error(w, pageBadState, http.StatusBadRequest)
		return
	}
	writePage(w, http.StatusOK, pageSignedIn)
	c.finish(callbackResult{values: q})
}

func writePage(w http.ResponseWriter, status int, page string) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_, _ = w.Write([]byte(page))
}

func (c *Callback) finish(r callbackResult) {
	c.once.Do(func() { c.result <- r })
}

// Wait returns the query of the accepted callback request. It ends on an error
// response, on ctx, or after timeout, and always stops the server.
func (c *Callback) Wait(ctx context.Context, timeout time.Duration) (url.Values, error) {
	defer c.Close()
	timer := time.NewTimer(timeout)
	defer timer.Stop()
	select {
	case r := <-c.result:
		return r.values, r.err
	case <-ctx.Done():
		return nil, ctx.Err()
	case <-timer.C:
		return nil, ErrCallbackTimeout
	}
}

// Close stops the server after the response being written, if any, is sent.
func (c *Callback) Close() {
	ctx, cancel := context.WithTimeout(context.Background(), shutdownTimeout)
	defer cancel()
	_ = c.srv.Shutdown(ctx)
}
