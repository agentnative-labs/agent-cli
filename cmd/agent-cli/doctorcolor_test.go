package main

import (
	"bytes"
	"fmt"
	"io"
	"strings"
	"testing"
	"text/tabwriter"

	"github.com/charmbracelet/colorprofile"
	"github.com/charmbracelet/x/ansi"
)

const (
	sgrGreen  = "\x1b[32m"
	sgrYellow = "\x1b[33m"
	sgrRed    = "\x1b[31m"
	sgrFaint  = "\x1b[2m"
	escByte   = "\x1b"
)

func colorLookups(on bool) lookups {
	l := presentLookups()
	l.color = func(io.Writer) bool { return on }
	return l
}

func sampleReport() *report {
	var r report
	r.add(statusOK, subject{item: "config"}, "/x/config.yaml loaded (needed for everything)")
	r.add(statusMissing, subject{item: "ctags"}, "not found (optional outline tool)")
	r.add(statusProblem, subject{item: "guard"}, "broken")
	return &r
}

func TestDoctorColorSGRAndStrippedEqualsPlain(t *testing.T) {
	r := sampleReport()
	var plain, colored bytes.Buffer
	r.print(&plain, false)
	r.print(&colored, true)
	out := colored.String()
	for _, want := range []string{
		sgrGreen + "ok" + ansi.ResetStyle, sgrYellow + "missing" + ansi.ResetStyle, sgrRed + "problem" + ansi.ResetStyle,
		sgrFaint + "(needed for everything)" + ansi.ResetStyle, sgrFaint + "(optional outline tool)" + ansi.ResetStyle,
		sgrGreen + "1 ok" + ansi.ResetStyle, sgrYellow + "1 missing" + ansi.ResetStyle, sgrRed + "1 problem" + ansi.ResetStyle,
	} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %q in %q", want, out)
		}
	}
	if got := ansi.Strip(out); got != plain.String() {
		t.Errorf("stripped differs from plain:\n%s\nvs\n%s", got, plain.String())
	}
}

func TestDoctorColorZeroCountsPlain(t *testing.T) {
	var r report
	r.add(statusOK, subject{item: "config"}, "loaded")
	var buf bytes.Buffer
	r.print(&buf, true)
	if !strings.Contains(buf.String(), ", 0 missing, 0 problem\n") {
		t.Errorf("zero counts should be plain: %q", buf.String())
	}
}

func TestDoctorColorFullRunMatchesPlain(t *testing.T) {
	cwd := doctorEnv(t, doctorConfig)
	t.Setenv(keyVar, fakeKeyValue)
	t.Setenv(orgVar, "acme")
	colored := runDoctor(t, colorLookups(true), "--cwd", cwd)
	plain := runDoctor(t, colorLookups(false), "--cwd", cwd)
	if !strings.Contains(colored, escByte) {
		t.Fatalf("no colour in %q", colored)
	}
	if ansi.Strip(colored) != plain {
		t.Errorf("stripped colour output differs from plain:\n%s\nvs\n%s", ansi.Strip(colored), plain)
	}
}

func TestColorAllowed(t *testing.T) {
	tests := []struct {
		name    string
		profile colorprofile.Profile
		env     map[string]string
		want    bool
	}{
		{"ansi unset", colorprofile.ANSI, nil, true},
		{"truecolor unset", colorprofile.TrueColor, nil, true},
		{"empty value", colorprofile.ANSI, map[string]string{envNoColor: ""}, true},
		{"value 1", colorprofile.ANSI, map[string]string{envNoColor: "1"}, false},
		{"value yes", colorprofile.ANSI, map[string]string{envNoColor: "yes"}, false},
		{"value on", colorprofile.ANSI, map[string]string{envNoColor: "on"}, false},
		{"value true", colorprofile.ANSI, map[string]string{envNoColor: "true"}, false},
		{"no tty", colorprofile.NoTTY, nil, false},
		{"ascii", colorprofile.ASCII, nil, false},
		{"no tty with empty value", colorprofile.NoTTY, map[string]string{envNoColor: ""}, false},
		{"ascii with empty value", colorprofile.ASCII, map[string]string{envNoColor: ""}, false},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := colorAllowed(tc.profile, func(k string) string { return tc.env[k] }); got != tc.want {
				t.Errorf("colorAllowed = %v, want %v", got, tc.want)
			}
		})
	}
}

func tabwriterReference(checks []check) string {
	var buf bytes.Buffer
	tw := tabwriter.NewWriter(&buf, 0, 0, 2, ' ', 0)
	for _, c := range checks {
		_, _ = fmt.Fprintf(tw, "%s\t%s\t%s\n", c.status, c.subject.item, c.detail)
	}
	_ = tw.Flush()
	return buf.String()
}

func TestDoctorPlainLayoutMatchesTabwriter(t *testing.T) {
	cases := map[string][]check{
		"different widths": {
			{statusOK, subject{item: "config"}, "/x/config.yaml loaded"},
			{statusMissing, subject{item: "ctags"}, "not found"},
			{statusProblem, subject{item: "image_model"}, "broken"},
		},
		"multi-byte": {
			{statusOK, subject{item: "yapılandırma"}, "dosya /tmp/üşğ okundu"},
			{statusMissing, subject{item: "ctags"}, "日本語 not found"},
		},
		"single row": {{statusOK, subject{item: "config"}, "loaded"}},
	}
	for name, checks := range cases {
		t.Run(name, func(t *testing.T) {
			r := report{checks: checks}
			var buf bytes.Buffer
			r.print(&buf, false)
			table, _, ok := strings.Cut(buf.String(), "summary: ")
			if !ok {
				t.Fatalf("no summary in %q", buf.String())
			}
			if want := tabwriterReference(checks); table != want {
				t.Errorf("layout differs from tabwriter:\n%q\nvs\n%q", table, want)
			}
		})
	}
}

func TestDoctorControlCharactersBecomeSpaces(t *testing.T) {
	var r report
	r.add(statusProblem, subject{item: "a\tb"}, "line1\nline2\x1b[31mred\x1b[0m")
	var buf bytes.Buffer
	r.print(&buf, false)
	want := "problem  a b  line1 line2 [31mred [0m\n"
	table, _, _ := strings.Cut(buf.String(), "summary: ")
	if table != want {
		t.Errorf("got %q, want %q", table, want)
	}
	if strings.Contains(buf.String(), escByte) || strings.Count(table, "\n") != 1 {
		t.Errorf("escape or extra line in %q", buf.String())
	}
}
