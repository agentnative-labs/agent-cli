package config

import (
	"strings"
	"testing"
)

const (
	tuiMain = "default_model: a/b\nproviders:\n  a:\n    base_url: http://localhost\n"
	tuiOn   = "tui:\n  tables: true\n"
	tuiOff  = "tui:\n  tables: false\n"
)

func TestRendersTables(t *testing.T) {
	cases := []struct {
		name, main, local string
		want              bool
	}{
		{name: "unset", main: tuiMain, want: true},
		{name: "empty section", main: tuiMain + "tui: {}\n", want: true},
		{name: "off", main: tuiMain + tuiOff},
		{name: "local off wins", main: tuiMain + tuiOn, local: tuiOff},
		{name: "local on wins", main: tuiMain + tuiOff, local: tuiOn, want: true},
		{name: "local unset keeps the main value", main: tuiMain + tuiOff, local: "tui: {}\n"},
	}
	for _, c := range cases {
		cfg, err := Load(machine(t, c.main, c.local))
		if err != nil {
			t.Fatalf("%s: %v", c.name, err)
		}
		if got := cfg.RendersTables(); got != c.want {
			t.Errorf("%s: RendersTables() = %v, want %v", c.name, got, c.want)
		}
	}
}

func TestTUIUnknownKeyIsRejected(t *testing.T) {
	_, err := Load(machine(t, tuiMain+"tui:\n  colour: true\n", ""))
	if err == nil || !strings.Contains(err.Error(), "colour") {
		t.Fatalf("error %v", err)
	}
}
