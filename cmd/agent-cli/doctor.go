package main

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"strings"

	"github.com/agentnative-labs/agent-cli/internal/claudecode"
	"github.com/agentnative-labs/agent-cli/internal/config"
	"github.com/agentnative-labs/agent-cli/internal/snapshot"
	"github.com/agentnative-labs/agent-cli/internal/subscription"
	"github.com/agentnative-labs/agent-cli/internal/tool"
)

const (
	cmdDoctor = "doctor"

	statusOK      = "ok"
	statusMissing = "missing"
	statusProblem = "problem"

	doctorPadding = 2
)

// lookups reach outside the binary; tests replace them so no real program or server is probed.
type lookups struct {
	ctags   func(hiddenEnv []string) (path, version, problem string)
	browser func() (name, path string, ok bool)
	path    func(command string) (string, error)
	claude  func(command string) (string, error)
	// account reads the stored sign-in of a provider name; tests avoid the keychain with it.
	account func(stateDir, name string) (subscription.Account, error)
	// color decides whether the report is coloured; nil means plain.
	color func(w io.Writer) bool
	git   func() (path, version string, err error)
	// latestRelease returns the newest published version without the tag prefix.
	latestRelease func(ctx context.Context) (string, error)
}

func realLookups() lookups {
	return lookups{ctags: tool.FindCtags, browser: tool.FindBrowser, path: exec.LookPath, claude: claudecode.FindBinary, account: storedAccount, color: detectColor, git: findGit,
		latestRelease: latestReleaseFrom(releaseAPIURL, &http.Client{Timeout: releaseTimeout})}
}

func findGit() (path, version string, err error) {
	return snapshot.FindGit(context.Background(), snapshot.GitProgram)
}

func storedAccount(stateDir, name string) (subscription.Account, error) {
	return subscription.AccountOf(realSignin().store(stateDir), name)
}

type check struct{ status, item, detail string }

// report collects the lines first so the columns align.
type report struct{ checks []check }

func (r *report) add(status, item, format string, args ...any) {
	r.checks = append(r.checks, check{status, item, fmt.Sprintf(format, args...)})
}

// oneLine keeps an error that spans lines, like the example config, on one report line.
func oneLine(err error) string {
	first, _, _ := strings.Cut(err.Error(), "\n")
	return strings.Join(strings.Fields(first), " ")
}

func doctorCommand(args []string, stdout, stderr io.Writer) int {
	return doctorWith(args, stdout, stderr, realLookups())
}

// doctorWith only reports: whatever it finds, the exit code stays 0 so nothing here gates the CLI.
func doctorWith(args []string, stdout, stderr io.Writer, look lookups) int {
	fs, cwdFlag := newCwdFlagSet(cmdDoctor, stderr)
	if err := fs.Parse(args); err != nil {
		return exitUsage
	}
	// A bad --cwd is a usage error, not a config problem: the config itself may be fine.
	if _, err := resolveCwd(*cwdFlag); err != nil {
		_, _ = fmt.Fprintf(stderr, "agent-cli: %v\n", err)
		return exitUsage
	}
	var r report
	var hidden []string
	checkVersion(&r, version, look)
	e, err := load(*cwdFlag, "")
	path, _ := config.DefaultPath()
	if err != nil {
		r.add(statusProblem, "config", "%s: %s (needed for everything)", path, oneLine(err))
	} else {
		cfg := e.snap.Config
		hidden = cfg.SecretEnv()
		r.add(statusOK, "config", "%s loaded (needed for everything)", path)
		checkProviders(&r, cfg, look)
		checkImageModel(&r, e.cwd, cfg)
		checkGuard(&r, cfg, look)
	}
	checkCtags(&r, hidden, look)
	checkBrowser(&r, look)
	checkGit(&r, look)
	if e != nil {
		checkCatalog(&r, e)
	}
	r.print(stdout, look.color != nil && look.color(stdout))
	return exitOK
}

// envSet treats an empty value as unset, like Provider.APIKey.
func envSet(name string) bool { return os.Getenv(name) != "" }
