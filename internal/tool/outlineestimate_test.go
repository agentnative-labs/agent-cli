package tool

import (
	"strings"
	"testing"
)

func estimateText(t *testing.T, lines int, out string) string {
	t.Helper()
	e := newFake(t, fakeCtags{out: out})
	res := e.run(t, e.source(t, "a.ts", lines))
	if res.IsError {
		t.Fatal(res.Text)
	}
	return res.Text
}

func TestOutlineEstimateNestedLastMethodEndsBeforeParentsSibling(t *testing.T) {
	out := tagLine("TypeScript", "class", "A", 1, "") +
		tagLine("TypeScript", "method", "m1", 2, scoped("A", "class")) +
		tagLine("TypeScript", "method", "m2", 5, scoped("A", "class")) +
		tagLine("TypeScript", "class", "B", 10, "")
	got := estimateText(t, 14, out)
	for _, want := range []string{"1-~9  class A", "2-~4    method m1", "5-~9    method m2", "10-~14  class B", outlineEstimateNote} {
		if !strings.Contains(got, want) {
			t.Errorf("missing %q in\n%s", want, got)
		}
	}
}

func TestOutlineEstimateLastSymbolEndsAtLastLine(t *testing.T) {
	got := estimateText(t, 30, tagLine("TypeScript", "function", "f", 4, ""))
	if !strings.Contains(got, "\n4-~30  function f\n") {
		t.Errorf("last symbol:\n%s", got)
	}
}

func TestOutlineEstimateOneLineSymbolPrintsOnlyStart(t *testing.T) {
	out := tagLine("TypeScript", "function", "f", 3, "") + tagLine("TypeScript", "function", "g", 4, "")
	got := estimateText(t, 4, out)
	if !strings.HasSuffix(got, "\n3  function f\n4  function g\n"+outlineStaleNote) {
		t.Errorf("one-line symbols:\n%s", got)
	}
	if strings.Contains(got, outlineEstimateNote) {
		t.Errorf("note without an estimate:\n%s", got)
	}
}

func TestOutlineEstimateKeepsRealEndsAndSkipsNote(t *testing.T) {
	out := tagLine("Go", "func", "a", 1, `, "end": 3`) + tagLine("Go", "func", "b", 5, `, "end": 9`)
	got := estimateText(t, 10, out)
	if !strings.Contains(got, "\n1-3  func a\n5-9  func b\n") || strings.Contains(got, outlineEstimateMark) {
		t.Errorf("real ends:\n%s", got)
	}
}

func requireLines(t *testing.T, got string, want ...string) {
	t.Helper()
	for _, w := range want {
		if !strings.Contains(got, "\n"+w+"\n") {
			t.Errorf("missing line %q in\n%s", w, got)
		}
	}
}

func TestOutlineEstimateIsCappedByParentWithRealEnd(t *testing.T) {
	out := tagLine("Go", "interface", "I", 1, `, "end": 6`) +
		tagLine("Go", "methodSpec", "m1", 2, scoped("I", "interface")) +
		tagLine("Go", "methodSpec", "m2", 3, scoped("I", "interface"))
	// The closing line belongs to the parent: m2 stops one line before it, m1 is left with its start.
	requireLines(t, estimateText(t, 10, out), "1-6  interface I", "2    methodSpec m1", "3-~5    methodSpec m2")
}

func TestOutlineEstimateIsCappedByParentWithEstimatedEnd(t *testing.T) {
	out := tagLine("TypeScript", "class", "Outer", 1, `, "end": 9`) +
		tagLine("TypeScript", "class", "Mid", 2, scoped("Outer", "class")) +
		tagLine("TypeScript", "method", "deep", 3, scoped("Mid", "class"))
	// Mid is capped by Outer's real end, and deep by Mid's capped estimate.
	requireLines(t, estimateText(t, 20, out), "1-9  class Outer", "2-~8    class Mid", "3-~8      method deep")
}

func TestOutlineChildAfterItsScopesRealEndIsFlatWithPrefix(t *testing.T) {
	out := tagLine("Go", "struct", "S", 1, `, "end": 3`) +
		tagLine("Go", "func", "Start", 5, scoped("main.S", "struct")+`, "end": 7`)
	requireLines(t, estimateText(t, 8, out), "1-3  struct S", "5-7  func S.Start")
}

func TestOutlineUnprefixedGoScopeIsKept(t *testing.T) {
	out := tagLine("Go", "func", "Start", 3, scoped("Server", "struct")+`, "end": 4`)
	requireLines(t, estimateText(t, 5, out), "3-4  func Server.Start")
}

func TestOutlineOutOfOrderTagsGiveTheSameOutput(t *testing.T) {
	tags := []string{
		tagLine("TypeScript", "class", "A", 1, ""),
		tagLine("TypeScript", "method", "m1", 2, scoped("A", "class")),
		tagLine("TypeScript", "method", "m2", 5, scoped("A", "class")),
		tagLine("TypeScript", "class", "B", 10, ""),
	}
	reversed := tags[3] + tags[1] + tags[2] + tags[0]
	if got, want := estimateText(t, 14, reversed), estimateText(t, 14, strings.Join(tags, "")); got != want {
		t.Errorf("out of order:\n%s\nin order:\n%s", got, want)
	}
}

func TestOutlineEstimateUsesOnlyListedSymbols(t *testing.T) {
	// The enumerator is excluded, so it must not end the enum's range.
	out := tagLine("TypeScript", "enum", "Color", 2, "") +
		tagLine("TypeScript", "enumerator", "Red", 3, scoped("Color", "enum")) +
		tagLine("TypeScript", "function", "f", 8, "")
	got := estimateText(t, 9, out)
	if !strings.Contains(got, "\n2-~7  enum Color\n") {
		t.Errorf("excluded symbol ended a range:\n%s", got)
	}
}
