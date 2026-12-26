package main

import (
	"context"
	"fmt"
	"io"
	"maps"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/agentnative-labs/agent-cli/internal/config"
)

const (
	cmdModels = "models"

	maxModelsArgs    = 2
	modelsIndent     = "  "
	modelsColumnGap  = 2
	refSeparator     = "/"
	claudeModelsNote = "Claude Code has no model list; its --model values (for example sonnet, opus, haiku) are passed through"
	notOfferedPrefix = "not offered: "
)

func modelsCommand(args []string, stdout, stderr io.Writer) int {
	return modelsWith(args, stdout, stderr, realSignin(), detectColor)
}

// modelsWith always asks the providers and then stores each complete list for completion and
// the start-up check; the config is never written.
// color decides whether the output is coloured; nil means plain.
func modelsWith(args []string, stdout, stderr io.Writer, s signin, color func(io.Writer) bool) int {
	fs := newUsageFlagSet(cmdModels, stderr, true)
	if err := fs.Parse(args); err != nil {
		return exitUsage
	}
	if fs.NArg() > maxModelsArgs {
		return targetFailure(stderr, usageError{"at most a provider name and a filter"})
	}
	path, err := config.DefaultPath()
	if err != nil {
		return failer(stderr)(err)
	}
	cfg, err := config.Load(path)
	if err != nil {
		return failer(stderr)(err)
	}
	for _, w := range cfg.Warnings {
		printWarning(stderr, w)
	}
	names, err := modelProviders(cfg, fs.Arg(0))
	if err != nil {
		return targetFailure(stderr, err)
	}
	filter := fs.Arg(1)
	ctx, stop := signalContext()
	defer stop()
	stateDir, stateErr := config.StateDir()
	useColor := color != nil && color(stdout)
	succeeded := 0
	eachProvider(ctx, names, func(i int, name string) {
		l := s.fetch(ctx, cfg, name, stateDir, stateErr)
		if i > 0 {
			_, _ = fmt.Fprintln(stdout)
		}
		printListing(stdout, useColor, cfg, l, filter)
		storeListing(stderr, cfg, stateDir, stateErr, l, s)
		if l.listed() {
			succeeded++
		}
	})
	if succeeded == 0 {
		return exitError
	}
	return exitOK
}

// eachProvider stops at cancellation (Ctrl-C) so the remaining providers are not asked and
// reported as cancelled one by one.
func eachProvider(ctx context.Context, names []string, visit func(i int, name string)) {
	for i, name := range names {
		if ctx.Err() != nil {
			return
		}
		visit(i, name)
	}
}

// modelProviders is every provider in name order, or only arg.
func modelProviders(cfg *config.Config, arg string) ([]string, error) {
	all := slices.Sorted(maps.Keys(cfg.Providers))
	if arg == "" {
		return all, nil
	}
	if _, ok := cfg.Providers[arg]; !ok {
		return nil, usageError{fmt.Sprintf("unknown provider %q; providers: %s", arg, listOrNone(all))}
	}
	return []string{arg}, nil
}

func printListing(w io.Writer, color bool, cfg *config.Config, l listing, filter string) {
	_, _ = fmt.Fprintf(w, "%s (%s)\n", plainCell(l.name), plainCell(l.typ))
	switch {
	case l.err != nil:
		_, _ = fmt.Fprintf(w, "%s%s\n", modelsIndent, paint(color, statusProblem, "error: "+plainCell(oneLine(l.err))))
		return
	case l.note != "":
		_, _ = fmt.Fprintf(w, "%s%s\n", modelsIndent, l.note)
		return
	}
	shown := filterModels(l.models, filter)
	printRows(w, modelRows(cfg, l.name, shown))
	_, _ = fmt.Fprintf(w, "%s%d of %d models shown\n", modelsIndent, len(shown), len(l.models))
	notOffered, mismatches := staleEntries(cfg, l.name, l.models)
	for _, e := range notOffered {
		_, _ = fmt.Fprintf(w, "%s%s\n", modelsIndent, paint(color, statusMissing, notOfferedPrefix+plainCell(e)))
	}
	for _, e := range mismatches {
		_, _ = fmt.Fprintf(w, "%s%s\n", modelsIndent, paint(color, statusMissing, plainCell(e)))
	}
}

// filterModels keeps the models whose id or display name contains filter, ignoring case.
func filterModels(models []liveModel, filter string) []liveModel {
	if filter == "" {
		return models
	}
	needle := strings.ToLower(filter)
	var out []liveModel
	for _, m := range models {
		if strings.Contains(strings.ToLower(m.id), needle) || strings.Contains(strings.ToLower(m.name), needle) {
			out = append(out, m)
		}
	}
	return out
}

// modelRows are the cells per model: reference, window, display name when it differs from the id, aliases.
func modelRows(cfg *config.Config, provider string, models []liveModel) [][]string {
	aliases := map[string][]string{}
	for _, alias := range slices.Sorted(maps.Keys(cfg.Models)) {
		ref := cfg.Models[alias]
		aliases[ref] = append(aliases[ref], alias)
	}
	rows := make([][]string, 0, len(models))
	for _, m := range models {
		ref := provider + refSeparator + m.id
		row := []string{plainCell(ref), "", "", plainCell(strings.Join(aliases[ref], ", "))}
		if m.window > 0 {
			row[1] = strconv.Itoa(m.window)
		}
		if m.name != m.id {
			row[2] = plainCell(m.name)
		}
		rows = append(rows, row)
	}
	return rows
}

// printRows pads on the plain cells and right-aligns the window column; trailing blanks are dropped.
func printRows(w io.Writer, rows [][]string) {
	var widths []int
	for _, row := range rows {
		for i, c := range row {
			if i >= len(widths) {
				widths = append(widths, 0)
			}
			widths[i] = max(widths[i], utf8.RuneCountInString(c))
		}
	}
	const windowColumn = 1
	for _, row := range rows {
		var b strings.Builder
		for i, c := range row {
			pad := strings.Repeat(" ", widths[i]-utf8.RuneCountInString(c)+modelsColumnGap)
			if i == windowColumn {
				b.WriteString(pad[:len(pad)-modelsColumnGap] + c + strings.Repeat(" ", modelsColumnGap))
			} else {
				b.WriteString(c + pad)
			}
		}
		_, _ = fmt.Fprintf(w, "%s%s\n", modelsIndent, strings.TrimRight(b.String(), " "))
	}
}
