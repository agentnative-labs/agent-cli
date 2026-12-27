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

	flagDoctorAgentHelp = "agent whose readiness --" + flagJSON + " reports (default: the agent a chat would pick)"
	errDoctorAgent      = "--" + flagAgent + " needs --" + flagJSON + ": the text report does not depend on an agent"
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

type check struct {
	status  string
	subject subject
	detail  string
}

// report collects the lines first so the columns align.
type report struct{ checks []check }

func (r *report) add(status string, s subject, format string, args ...any) {
	r.checks = append(r.checks, check{status, s, fmt.Sprintf(format, args...)})
}

// oneLine keeps an error that spans lines, like the example config, on one report line.
func oneLine(err error) string {
	first, _, _ := strings.Cut(err.Error(), "\n")
	return strings.Join(strings.Fields(first), " ")
}

func doctorCommand(args []string, stdout, stderr io.Writer) int {
	return doctorWith(args, stdout, stderr, realLookups())
}

// doctorWith reports; the text form exits 0 whatever it finds. With --json the exit code
// says whether a chat could start, and nothing touches the network, since hosts call it often.
func doctorWith(args []string, stdout, stderr io.Writer, look lookups) int {
	fs, f := newDoctorFlagSet(stderr)
	if err := fs.Parse(args); err != nil {
		return exitUsage
	}
	if *f.agent != "" && !*f.json {
		_, _ = fmt.Fprintf(stderr, "agent-cli: %s\n\n%s", errDoctorAgent, usage)
		return exitUsage
	}
	// A bad --cwd is a usage error, not a config problem: the config itself may be fine.
	if _, err := resolveCwd(*f.cwd); err != nil {
		_, _ = fmt.Fprintf(stderr, "agent-cli: %v\n", err)
		return exitUsage
	}
	var r report
	if *f.json {
		r.add(statusOK, versionSubject, "%s", version)
	} else {
		checkVersion(&r, version, look)
	}
	e := checkSetup(&r, *f.cwd, look)
	if !*f.json {
		r.print(stdout, look.color != nil && look.color(stdout))
		return exitOK
	}
	fail := failer(stderr)
	out, reason := r.readiness(e, *f.agent)
	if err := writeJSON(stdout, out); err != nil {
		return fail(err)
	}
	if reason != nil {
		return fail(reason)
	}
	if !out.Ready {
		return exitError
	}
	return exitOK
}

// checkSetup adds every row but the version; the result is nil when the config did not load.
func checkSetup(r *report, cwdFlag string, look lookups) *env {
	s := subject{kind: rowConfig, item: "config"}
	var hidden []string
	e, err := load(cwdFlag, "")
	path, _ := config.DefaultPath()
	if err != nil {
		r.add(statusProblem, s, "%s: %s (needed for everything)", path, oneLine(err))
	} else {
		cfg := e.snap.Config
		hidden = cfg.SecretEnv()
		r.add(statusOK, s, "%s loaded (needed for everything)", path)
		checkProviders(r, cfg, look)
		checkImageModel(r, e.cwd, cfg)
		checkGuard(r, cfg, look)
	}
	checkCtags(r, hidden, look)
	checkBrowser(r, look)
	checkGit(r, look)
	if e != nil {
		checkCatalog(r, e)
	}
	return e
}

// envSet treats an empty value as unset, like Provider.APIKey.
func envSet(name string) bool { return os.Getenv(name) != "" }
