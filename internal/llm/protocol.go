package llm

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"
	"unicode"
)

const (
	pathChatCompletions = "/chat/completions"
	pathResponses       = "/responses"

	// maxServerText bounds a server supplied error code or message in an error text.
	maxServerText = 300
)

// ErrSignInRefused is returned when the provider refused a freshly refreshed token too.
// It names no provider, so the run loop adds SignInHint.
var ErrSignInRefused = errors.New("the sign-in was refused (HTTP 401)")

// signInHintFormat is shared by every sign-in failure (missing, ended, refused), so all of
// them give the same advice; both the token source and the run loop import this package.
const signInHintFormat = "sign in with /login %[1]s in chat or agent-cli login %[1]s"

// SignInHint tells the user how to sign in to the named provider again.
func SignInHint(provider string) string {
	return fmt.Sprintf(signInHintFormat, provider)
}

// protocol is what differs between the wire protocols; the attempt loop, retries,
// timeouts and cancellation are shared.
type protocol struct {
	path        string
	encode      func(Request) ([]byte, error)
	parse       func(*bufio.Reader, func(Delta)) (Response, error)
	statusError func(code int, body []byte) error
	retryStatus func(code int, retryAfter time.Duration) bool
	// planUsage reads plan usage windows from response headers; nil when the protocol has none.
	planUsage func(h http.Header, now time.Time) []PlanWindow
}

func protocolFor(name string) (protocol, error) {
	switch name {
	case ProtocolChatCompletions:
		return protocol{path: pathChatCompletions, encode: encodeChat, parse: parseStream, statusError: chatStatusError, retryStatus: chatRetryStatus}, nil
	case ProtocolResponses:
		return protocol{path: pathResponses, encode: encodeResponses, parse: parseResponses, statusError: responsesStatusError, retryStatus: responsesRetryStatus, planUsage: headerPlanUsage}, nil
	}
	return protocol{}, fmt.Errorf("unknown provider protocol %q", name)
}

func chatStatusError(code int, body []byte) error {
	return fmt.Errorf("provider returned HTTP %d: %s", code, strings.TrimSpace(string(body)))
}

func chatRetryStatus(code int, _ time.Duration) bool {
	return code == http.StatusTooManyRequests || code >= http.StatusInternalServerError
}

// responsesRetryStatus retries a 429 only when the provider says when: a plan usage
// limit answers 429 too, and retrying it blindly only burns the remaining budget.
func responsesRetryStatus(code int, retryAfter time.Duration) bool {
	if code == http.StatusTooManyRequests {
		return retryAfter > 0
	}
	return code >= http.StatusInternalServerError
}

// bearer yields the token for each attempt: the static key, or one from Auth.
type bearer struct {
	auth      Auth
	key       string
	next      string
	refreshed bool
}

func (b *bearer) token(ctx context.Context) (string, error) {
	if b.auth == nil {
		return b.key, nil
	}
	if t := b.next; t != "" {
		b.next = ""
		return t, nil
	}
	return b.auth.Token(ctx)
}

// refresh allows one forced refresh per request; a second refusal means the sign-in itself is gone.
func (b *bearer) refresh(ctx context.Context, rejected string) error {
	if b.refreshed {
		return ErrSignInRefused
	}
	b.refreshed = true
	t, err := b.auth.ForceRefresh(ctx, rejected)
	if err != nil {
		return err
	}
	b.next = t
	return nil
}

// cleanServerText strips control characters from server supplied text and bounds its length.
func cleanServerText(s string) string {
	s = strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return ' '
		}
		return r
	}, s)
	s = strings.TrimSpace(s)
	if r := []rune(s); len(r) > maxServerText {
		s = string(r[:maxServerText])
	}
	return s
}
