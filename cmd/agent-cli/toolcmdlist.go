package main

import (
	"cmp"
	"fmt"
	"io"
	"maps"
	"slices"
	"strings"
	"text/tabwriter"

	"github.com/agentnative-labs/agent-cli/internal/tool"
	"github.com/agentnative-labs/agent-cli/internal/toollog"
)

const (
	toolTopAgents       = 3
	toolUsageDateLayout = "2006-01-02"
	tabPad              = 2
	// listDescRunes keeps list rows on one line without asking the terminal for its width.
	listDescRunes = 60
	sentenceEnd   = ". "
	ellipsis      = "..."
	requiredLabel = "required"
	optionalLabel = "optional"
)

// listTools prints one line per registry tool with its usage counts, then the tools that
// only appear in the log (the agent tool, tools removed since).
func listTools(te toolEnv, stdout, stderr io.Writer) int {
	var sum toollog.Summary
	if log := toollog.New(te.stateDir); log != nil {
		var err error
		if sum, err = toollog.Read(log.Path); err != nil {
			printWarning(stderr, "usage log: "+err.Error())
		}
	}
	total := 0
	for _, st := range sum.Tools {
		total += st.Calls
	}
	if total == 0 {
		_, _ = fmt.Fprintln(stdout, "no usage recorded yet")
	} else {
		_, _ = fmt.Fprintf(stdout, "usage since %s (%d calls)\n", sum.Earliest.Local().Format(toolUsageDateLayout), total)
	}
	names := te.reg.Names()
	for _, name := range slices.Sorted(maps.Keys(sum.Tools)) {
		if _, ok := te.reg.Get(name); !ok {
			names = append(names, name)
		}
	}
	w := tabwriter.NewWriter(stdout, 0, 0, tabPad, ' ', 0)
	for _, name := range names {
		var desc string
		if t, ok := te.reg.Get(name); ok {
			desc = shortDescription(t.Description())
		}
		st := sum.Tools[name]
		if st == nil {
			st = &toollog.ToolStats{}
		}
		_, _ = fmt.Fprintf(w, "%s\t%d calls\t%d errors\t%s\t%s\n", name, st.Calls, st.Errors, topAgents(st.Agents), desc)
	}
	_ = w.Flush()
	return exitOK
}

// shortDescription is the first sentence of the first line, cut to listDescRunes runes.
func shortDescription(full string) string {
	line, _, _ := strings.Cut(full, "\n")
	if i := strings.Index(line, sentenceEnd); i >= 0 {
		line = line[:i+1]
	}
	r := []rune(line)
	if len(r) > listDescRunes {
		return string(r[:listDescRunes-len(ellipsis)]) + ellipsis
	}
	return line
}

// topAgents is "name count" pairs of the busiest agents, ties by name.
func topAgents(counts map[string]int) string {
	names := slices.Sorted(maps.Keys(counts))
	slices.SortStableFunc(names, func(a, b string) int { return cmp.Compare(counts[b], counts[a]) })
	var parts []string
	for _, n := range names[:min(len(names), toolTopAgents)] {
		parts = append(parts, fmt.Sprintf("%s %d", n, counts[n]))
	}
	return strings.Join(parts, ", ")
}

// printToolHelp shows the description and each parameter, required ones first in schema order.
func printToolHelp(w io.Writer, t tool.Tool) {
	s := t.Schema()
	var positional []string
	for _, key := range s.Required {
		positional = append(positional, strings.ToUpper(key))
	}
	_, _ = fmt.Fprintf(w, "%s\n\nUsage: agent-cli tool %s [flags] %s\n\nParameters:\n", t.Description(), t.Name(), strings.Join(positional, " "))
	keys := slices.Clone(s.Required)
	for _, key := range slices.Sorted(maps.Keys(s.Properties)) {
		if !slices.Contains(s.Required, key) {
			keys = append(keys, key)
		}
	}
	tw := tabwriter.NewWriter(w, 0, 0, tabPad, ' ', 0)
	for _, key := range keys {
		p := s.Properties[key]
		label := optionalLabel
		if slices.Contains(s.Required, key) {
			label = requiredLabel
		}
		desc := p.Description
		if len(p.Enum) > 0 {
			desc = strings.TrimSpace(desc + " (one of: " + strings.Join(p.Enum, ", ") + ")")
		}
		_, _ = fmt.Fprintf(tw, "  %s%s\t%s\t%s\t%s\n", flagPrefix+flagPrefix, key, p.Type, label, desc)
	}
	_ = tw.Flush()
}
