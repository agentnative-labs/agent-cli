package tool

import (
	"context"
	"fmt"
	"os/exec"
	"strings"
	"syscall"
	"time"
)

const (
	ctagsName          = "ctags"
	uctagsName         = "uctags"
	universalCtagsName = "universal-ctags"
	ctagsHomebrew      = "/opt/homebrew/bin/ctags"
	ctagsLocal         = "/usr/local/bin/ctags"

	ctagsVersionFlag  = "--version"
	ctagsFeaturesFlag = "--list-features"
	// ctagsIdentity is in the first version line of Universal Ctags and of no other ctags.
	ctagsIdentity     = "Universal Ctags"
	ctagsJSONFeature  = "json"
	ctagsProbeTimeout = 5 * time.Second
	// ctagsDiscoveryTimeout bounds the whole search, so several hung candidates cannot add up.
	ctagsDiscoveryTimeout = 10 * time.Second

	ctagsNotFound      = "no ctags program was found"
	ctagsNotUniversal  = "%s is not Universal Ctags (macOS ships the old BSD ctags)"
	ctagsWithoutJSON   = "%s is Universal Ctags but was built without JSON support"
	ctagsProbeWaitDone = 500 * time.Millisecond
)

// ctagsCandidates are tried in order: names on PATH, then the usual package manager locations,
// because on macOS the first `ctags` on PATH is often the BSD one.
var ctagsCandidates = []string{ctagsName, uctagsName, universalCtagsName, ctagsHomebrew, ctagsLocal}

// FindCtags returns the first candidate that is Universal Ctags with JSON output, with the first
// line of its version output. Without one, path is empty and problem says what is missing.
// hiddenEnv names variables kept out of the probe's environment.
func FindCtags(hiddenEnv []string) (path, version, problem string) {
	ctx, cancel := context.WithTimeout(context.Background(), ctagsDiscoveryTimeout)
	defer cancel()
	return findCtags(ctx, exec.LookPath, hiddenEnv)
}

// findCtags stops probing when ctx ends; the caller tells a cut short search from a finished one.
func findCtags(ctx context.Context, look func(string) (string, error), hiddenEnv []string) (path, version, problem string) {
	seen := map[string]bool{}
	var notUniversal, noJSON string
	for _, c := range ctagsCandidates {
		if ctx.Err() != nil {
			break
		}
		p, err := look(c)
		if err != nil || seen[p] {
			continue
		}
		seen[p] = true
		v, ok := ctagsVersion(ctx, p, hiddenEnv)
		switch {
		case !ok:
			if notUniversal == "" {
				notUniversal = p
			}
		case !ctagsHasJSON(ctx, p, hiddenEnv):
			if noJSON == "" {
				noJSON = p
			}
		default:
			return p, v, ""
		}
	}
	switch {
	case noJSON != "":
		problem = fmt.Sprintf(ctagsWithoutJSON, noJSON)
	case notUniversal != "":
		problem = fmt.Sprintf(ctagsNotUniversal, notUniversal)
	default:
		problem = ctagsNotFound
	}
	return "", "", problem
}

// ctagsVersion reports the first version line and whether the program is Universal Ctags.
func ctagsVersion(ctx context.Context, path string, hiddenEnv []string) (string, bool) {
	out, err := ctagsProbe(ctx, path, hiddenEnv, ctagsVersionFlag)
	if err != nil {
		return "", false
	}
	line, _, _ := strings.Cut(out, "\n")
	line = strings.TrimSpace(cleanText(line))
	return line, strings.Contains(line, ctagsIdentity)
}

func ctagsHasJSON(ctx context.Context, path string, hiddenEnv []string) bool {
	out, err := ctagsProbe(ctx, path, hiddenEnv, ctagsFeaturesFlag)
	if err != nil {
		return false
	}
	for _, line := range strings.Split(out, "\n") {
		if f := strings.Fields(line); len(f) > 0 && f[0] == ctagsJSONFeature {
			return true
		}
	}
	return false
}

// ctagsProbe returns the program's standard output; a hung program is killed at the timeout or
// when ctx ends.
func ctagsProbe(ctx context.Context, path string, hiddenEnv []string, flag string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, ctagsProbeTimeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, path, flag)
	cmd.Env = childEnv(hiddenEnv)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	cmd.Cancel = func() error { return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL) }
	cmd.WaitDelay = ctagsProbeWaitDone
	out, err := cmd.Output()
	return string(out), err
}
