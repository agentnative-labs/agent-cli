package tool

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"
)

const (
	lightpandaName      = "lightpanda"
	chromiumName        = "chromium"
	chromiumBrowserName = "chromium-browser"
	googleChromeName    = "google-chrome"
	braveName           = "brave-browser"
	edgeName            = "microsoft-edge"
	braveApp            = "/Applications/Brave Browser.app/Contents/MacOS/Brave Browser"
	chromeApp           = "/Applications/Google Chrome.app/Contents/MacOS/Google Chrome"
	chromiumApp         = "/Applications/Chromium.app/Contents/MacOS/Chromium"
	edgeApp             = "/Applications/Microsoft Edge.app/Contents/MacOS/Microsoft Edge"

	lightpandaFetch    = "fetch"
	lightpandaDump     = "--dump"
	lightpandaMarkdown = "markdown"
	// The project collects no telemetry (D3), so lightpanda's usage reporting is switched off.
	lightpandaTelemetryEnv = "LIGHTPANDA_DISABLE_TELEMETRY"
	lightpandaTelemetryOff = "true"

	flagHeadless       = "--headless=new"
	flagDisableGPU     = "--disable-gpu"
	flagNoFirstRun     = "--no-first-run"
	flagNoBrowserCheck = "--no-default-browser-check"
	flagUserDataDir    = "--user-data-dir="
	flagVirtualTime    = "--virtual-time-budget="
	flagDumpDOM        = "--dump-dom"
	// browserVirtualTimeMS is how much virtual time page scripts get before the DOM is dumped.
	browserVirtualTimeMS = 5000

	browserProfilePattern = "agent-cli-browser-*"
	// browserStopGrace is how long the process group has to exit after SIGTERM before SIGKILL.
	browserStopGrace = time.Second
	// A grandchild outside the group can hold the output pipe open; stop waiting for it after this.
	browserWaitDelay = 500 * time.Millisecond
	browserErrorTail = 300
)

// browserCandidates are tried in order: names on PATH, then macOS application binaries.
var browserCandidates = []string{
	lightpandaName, chromiumName, chromiumBrowserName, googleChromeName, braveName, edgeName,
	braveApp, chromeApp, chromiumApp, edgeApp,
}

type browser struct {
	name, path string
	lightpanda bool
}

// FindBrowser reports the name and path of the first browser candidate that exists.
func FindBrowser() (name, path string, ok bool) {
	b, ok := WebFetch{}.findBrowser()
	return b.name, b.path, ok
}

func (t WebFetch) findBrowser() (browser, bool) {
	look := t.lookPath
	if look == nil {
		look = exec.LookPath
	}
	for _, c := range browserCandidates {
		if path, err := look(c); err == nil {
			return browser{name: filepath.Base(c), path: path, lightpanda: c == lightpandaName}, true
		}
	}
	return browser{}, false
}

// render runs the browser in a throwaway directory that is also a Chromium's profile, so the
// user's own profile, cookies and logins are never used.
func (t WebFetch) render(ctx context.Context, b browser, u *url.URL) (page, error) {
	dir, err := os.MkdirTemp("", browserProfilePattern)
	if err != nil {
		return page{}, err
	}
	defer func() { _ = os.RemoveAll(dir) }()
	// The URL goes on the command line, which any local user can list, so credentials stay out.
	target := withoutUserinfo(u)
	env := childEnv(t.HiddenEnv)
	var args []string
	if b.lightpanda {
		args = []string{lightpandaFetch, lightpandaDump, lightpandaMarkdown, target.String()}
		env = append(env, lightpandaTelemetryEnv+envSep+lightpandaTelemetryOff)
	} else {
		args = []string{
			flagHeadless, flagDisableGPU, flagNoFirstRun, flagNoBrowserCheck, flagUserDataDir + dir,
			flagVirtualTime + strconv.Itoa(browserVirtualTimeMS), flagDumpDOM, target.String(),
		}
	}
	out, leftover, err := t.runBrowser(ctx, b.path, dir, args, env)
	if err != nil {
		return page{}, err
	}
	p := page{url: u.Redacted(), via: b.name, rendered: true, truncated: out.truncated, leftover: leftover}
	if b.lightpanda {
		p.text = cleanText(string(out.buf))
	} else {
		text, cut := htmlToText(string(out.buf), target, t.bodyLimit())
		p.text, p.textCut = cleanText(text), cut
	}
	if strings.TrimSpace(p.text) == "" {
		return page{}, errBrowserEmpty
	}
	return p, nil
}

// runBrowser reports leftover when a helper held the output open past the browser's exit.
func (t WebFetch) runBrowser(ctx context.Context, path, dir string, args, env []string) (out *headBuffer, leftover bool, err error) {
	timeout := cmp.Or(t.BrowserTimeout, DefaultBrowserTimeout)
	runCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	cmd := exec.Command(path, args...)
	cmd.Dir = dir
	cmd.Env = env
	// Setsid detaches the browser from the terminal and makes it a process group leader, so its
	// helper processes are stopped with it.
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	out, errTail := &headBuffer{limit: t.bodyLimit()}, &tailBuffer{limit: browserErrorTail}
	cmd.Stdout, cmd.Stderr = out, errTail
	cmd.WaitDelay = browserWaitDelay
	if err := cmd.Start(); err != nil {
		return nil, false, err
	}
	exited, stopped := make(chan struct{}), make(chan struct{})
	go func() {
		defer close(stopped)
		stopGroup(runCtx, cmd.Process.Pid, exited)
	}()
	err = cmd.Wait()
	close(exited)
	<-stopped
	// Helpers left in the group would outlive the call and could keep the profile directory in
	// use; usually the group is already gone and the kill fails with ESRCH, which is fine.
	_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
	switch {
	case ctx.Err() != nil:
		return nil, false, ctx.Err()
	case errors.Is(runCtx.Err(), context.DeadlineExceeded):
		return nil, false, fmt.Errorf("timed out after %s; process group killed", timeout)
	case errors.Is(err, exec.ErrWaitDelay):
		return out, true, nil
	case err != nil:
		return nil, false, fmt.Errorf("%v: %s", err, strings.Join(strings.Fields(cleanText(string(errTail.buf))), " "))
	}
	return out, false, nil
}

// stopGroup sends SIGTERM to the process group when ctx ends and SIGKILL after a grace period.
func stopGroup(ctx context.Context, pid int, exited <-chan struct{}) {
	select {
	case <-exited:
		return
	case <-ctx.Done():
	}
	_ = syscall.Kill(-pid, syscall.SIGTERM)
	select {
	case <-exited:
	case <-time.After(browserStopGrace):
		_ = syscall.Kill(-pid, syscall.SIGKILL)
	}
}

// headBuffer keeps the first limit bytes and accepts the rest unread, so the child never blocks.
type headBuffer struct {
	limit     int
	buf       []byte
	truncated bool
}

func (b *headBuffer) Write(p []byte) (int, error) {
	n := len(p)
	if room := b.limit - len(b.buf); len(p) > room {
		b.truncated = true
		p = p[:max(room, 0)]
	}
	b.buf = append(b.buf, p...)
	return n, nil
}

// tailBuffer keeps the last limit bytes, where a failing program says why.
type tailBuffer struct {
	limit int
	buf   []byte
}

func (b *tailBuffer) Write(p []byte) (int, error) {
	n := len(p)
	if len(p) > b.limit {
		p = p[len(p)-b.limit:]
	}
	b.buf = append(b.buf, p...)
	if over := len(b.buf) - b.limit; over > 0 {
		b.buf = append(b.buf[:0], b.buf[over:]...)
	}
	return n, nil
}
