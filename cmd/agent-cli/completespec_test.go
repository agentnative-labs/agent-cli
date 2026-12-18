package main

import (
	"flag"
	"go/ast"
	"go/parser"
	"go/token"
	"io"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
)

// realFlagSets builds the flag sets the way the commands do; commands without flags
// still get their set, so a flag added later is caught.
func realFlagSets() map[string]*flag.FlagSet {
	var chat chatFlags
	runSet, _ := newRunFlagSet(io.Discard)
	agentsSet, _ := newCwdFlagSet(cmdAgents, io.Discard)
	doctorSet, _ := newCwdFlagSet(cmdDoctor, io.Discard)
	sessionsSet, _, _ := newSessionsFlagSet(io.Discard)
	profileSet, _ := newProfileFlagSet(io.Discard)
	toolSet, _, _, _ := newToolFlagSet(io.Discard)
	return map[string]*flag.FlagSet{
		cmdChat:     newChatFlagSet(&chat, io.Discard),
		cmdRun:      runSet,
		cmdAgents:   agentsSet,
		cmdDoctor:   doctorSet,
		cmdSessions: sessionsSet,
		cmdProfile:  profileSet,
		cmdTool:     toolSet,
		cmdLogin:    newUsageFlagSet(cmdLogin, io.Discard, true),
		cmdLogout:   newUsageFlagSet(cmdLogout, io.Discard, false),
		cmdModels:   newUsageFlagSet(cmdModels, io.Discard, true),
	}
}

func TestCompletionTableMatchesFlagSets(t *testing.T) {
	sets := realFlagSets()
	seen := map[string]bool{}
	for _, spec := range allSpecs() {
		if seen[spec.name] {
			t.Errorf("%s is in the table twice", spec.name)
		}
		seen[spec.name] = true
		var table, registered []string
		for _, f := range spec.flags {
			table = append(table, f.name)
			if f.help == "" || strings.ContainsAny(f.help, "'\\\t\n") {
				t.Errorf("%s --%s: help %q is empty or not shell safe", spec.name, f.name, f.help)
			}
		}
		if fs, ok := sets[spec.name]; ok {
			fs.VisitAll(func(f *flag.Flag) { registered = append(registered, f.Name) })
		}
		slices.Sort(table)
		slices.Sort(registered)
		if !slices.Equal(table, registered) {
			t.Errorf("%s: table flags %v, real flags %v", spec.name, table, registered)
		}
	}
	for name := range sets {
		if !seen[name] {
			t.Errorf("flag set %s has no table entry", name)
		}
	}
}

// dispatched reads the case labels of run in the package sources and resolves their string constants.
func dispatched(t *testing.T) []string {
	t.Helper()
	paths, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}
	fset := token.NewFileSet()
	consts := map[string]string{}
	var runFn *ast.FuncDecl
	for _, path := range paths {
		if strings.HasSuffix(path, "_test.go") {
			continue
		}
		file, err := parser.ParseFile(fset, path, nil, 0)
		if err != nil {
			t.Fatal(err)
		}
		for _, decl := range file.Decls {
			switch d := decl.(type) {
			case *ast.FuncDecl:
				if d.Name.Name == "run" && d.Recv == nil {
					runFn = d
				}
			case *ast.GenDecl:
				for _, spec := range d.Specs {
					vs, ok := spec.(*ast.ValueSpec)
					if !ok || d.Tok != token.CONST || len(vs.Names) != len(vs.Values) {
						continue
					}
					for i, v := range vs.Values {
						if lit, ok := v.(*ast.BasicLit); ok && lit.Kind == token.STRING {
							consts[vs.Names[i].Name], _ = strconv.Unquote(lit.Value)
						}
					}
				}
			}
		}
	}
	if runFn == nil {
		t.Fatal("run not found")
	}
	var names []string
	ast.Inspect(runFn.Body, func(n ast.Node) bool {
		if cc, ok := n.(*ast.CaseClause); ok {
			for _, e := range cc.List {
				id, ok := e.(*ast.Ident)
				if !ok || consts[id.Name] == "" {
					t.Errorf("case label %v is not a string constant", e)
					continue
				}
				names = append(names, consts[id.Name])
			}
		}
		return true
	})
	return names
}

func TestCompletionTableCoversDispatch(t *testing.T) {
	got := dispatched(t)
	if len(got) < len(commandSpecs) {
		t.Fatalf("found only %v", got)
	}
	var table []string
	for _, s := range commandSpecs {
		table = append(table, s.name)
	}
	var visible []string
	for _, name := range got {
		if name != cmdComplete {
			visible = append(visible, name)
		}
	}
	slices.Sort(table)
	slices.Sort(visible)
	if !slices.Equal(table, visible) {
		t.Fatalf("table %v, dispatched %v", table, visible)
	}
}

func TestCompletionTableKinds(t *testing.T) {
	known := []valueKind{kindNone, kindAgent, kindModel, kindProfile, kindSession, kindDir, kindProvider, kindSignin, kindShell, kindTool}
	for _, spec := range allSpecs() {
		if !slices.Contains(known, spec.arg) {
			t.Errorf("%s: unknown argument kind %q", spec.name, spec.arg)
		}
		for _, f := range spec.flags {
			if !slices.Contains(known, f.value) {
				t.Errorf("%s --%s: unknown kind %q", spec.name, f.name, f.value)
			}
		}
	}
	for _, s := range commandSpecs {
		if !strings.Contains(usage, "agent-cli "+s.name) {
			t.Errorf("usage lacks %s", s.name)
		}
	}
	if strings.Contains(usage, cmdComplete) {
		t.Error("the hidden command is in the usage text")
	}
}
