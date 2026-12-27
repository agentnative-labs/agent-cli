package main

// valueKind says what a flag or a positional argument takes, which decides how the shell
// completes it. The dynamic kinds are the arguments of the hidden __complete subcommand.
type valueKind string

const (
	kindNone     valueKind = ""
	kindAgent    valueKind = "agents"
	kindModel    valueKind = "models"
	kindProfile  valueKind = "profiles"
	kindSession  valueKind = "sessions"
	kindProvider valueKind = "providers"
	kindSignin   valueKind = "signin-providers"
	kindTool     valueKind = "tools"
	// kindDir and kindShell are answered by the script itself.
	kindDir   valueKind = "dir"
	kindShell valueKind = "shells"

	shellZsh  = "zsh"
	shellBash = "bash"

	cmdCompletion = "completion"
	// cmdComplete is hidden: it is not in the usage text, the table or the README.
	cmdComplete = "__complete"
)

var shellNames = []string{shellZsh, shellBash}

type flagSpec struct {
	name, help string
	value      valueKind
}

// cmdSpec describes one command line for completion; arg is the kind of its first
// positional argument.
type cmdSpec struct {
	name, help string
	flags      []flagSpec
	arg        valueKind
}

// chatSpec is the bare invocation. Both scripts are generated from it and commandSpecs,
// so a new flag or subcommand is one entry here (a test compares them with the real flag sets).
var chatSpec = cmdSpec{name: cmdChat, flags: []flagSpec{
	{flagAgent, "primary agent", kindAgent},
	{flagModel, "model alias or provider/model-id", kindModel},
	{flagProfile, "model profile for this process", kindProfile},
	{flagCwd, "working directory", kindDir},
	{flagContinue, "resume the latest session here", kindNone},
	{flagContinueShort, "resume the latest session here", kindNone},
	{flagResume, "resume a session by id or prefix", kindSession},
	{flagSessionID, "new session with this UUID", kindNone},
}}

var commandSpecs = []cmdSpec{
	{name: cmdRun, help: "headless run", flags: []flagSpec{
		{flagAgent, "primary agent", kindAgent},
		{flagModel, "model alias or provider/model-id", kindModel},
		{flagProfile, "model profile for this process", kindProfile},
		{flagJSON, "emit NDJSON events", kindNone},
		{flagBare, "send only the prompt", kindNone},
		{flagCwd, "working directory", kindDir},
	}},
	{name: cmdAgents, help: "list agents, skills and warnings", flags: []flagSpec{
		{flagJSON, "print the agents as JSON", kindNone},
		{flagCwd, "working directory", kindDir},
	}},
	{name: cmdSessions, help: "list stored sessions", flags: []flagSpec{
		{flagAll, "sessions of every directory", kindNone},
		{flagCwd, "working directory", kindDir},
	}},
	{name: cmdDoctor, help: "check what the features need", flags: []flagSpec{
		{flagJSON, "print the report as JSON", kindNone},
		{flagAgent, "agent the JSON readiness is about", kindAgent},
		{flagCwd, "working directory", kindDir},
	}},
	{name: cmdLogin, help: "sign in to a subscription provider", arg: kindSignin},
	{name: cmdLogout, help: "sign out and remove the tokens", arg: kindSignin},
	{name: cmdModels, help: "list the models the providers offer", arg: kindProvider},
	{name: cmdProfile, help: "show or store the profile", flags: []flagSpec{
		{flagClear, "remove the stored profile", kindNone},
		{flagProject, "store or clear the project profile", kindNone},
	}, arg: kindProfile},
	{name: cmdTool, help: "run a tool by hand, or list the tools", flags: []flagSpec{
		{flagAgent, "agent the call runs as", kindAgent},
		{flagCwd, "working directory", kindDir},
		{flagProfile, "model profile for this process", kindProfile},
	}, arg: kindTool},
	{name: cmdCompletion, help: "print a shell completion script", arg: kindShell},
	{name: cmdVersion, help: "print the version"},
}
