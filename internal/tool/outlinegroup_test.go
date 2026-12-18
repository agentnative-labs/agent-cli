package tool

import (
	"fmt"
	"strings"
	"testing"
)

func goConst(name string, line int) string {
	return tagLine("Go", "const", name, line, "")
}

func TestOutlineGroupsARunOfTwo(t *testing.T) {
	out := goConst("A", 1) + goConst("B", 2) + tagLine("Go", "func", "f", 4, `, "end": 5`)
	got := estimateText(t, 5, out)
	requireLines(t, got, "1-~3  const (2): A, B", "4-5  func f")
}

func TestOutlineGroupCutsNamesAfterTheCap(t *testing.T) {
	var out strings.Builder
	for i := 1; i <= outlineGroupNames+2; i++ {
		out.WriteString(goConst(fmt.Sprintf("c%d", i), i))
	}
	got := estimateText(t, 10, out.String())
	requireLines(t, got, "1-~10  const (8): c1, c2, c3, c4, c5, c6, ...")
	if !strings.Contains(got, "8 symbols") {
		t.Errorf("header counts symbols, not lines:\n%s", got)
	}
	var six strings.Builder
	for i := 1; i <= outlineGroupNames; i++ {
		six.WriteString(goConst(fmt.Sprintf("c%d", i), i))
	}
	requireLines(t, estimateText(t, 10, six.String()), "1-~10  const (6): c1, c2, c3, c4, c5, c6")
}

func TestOutlineGroupIsBrokenByAnotherSymbol(t *testing.T) {
	out := goConst("A", 1) + tagLine("Go", "func", "f", 2, `, "end": 2`) + goConst("B", 3) + goConst("C", 4)
	got := estimateText(t, 5, out)
	requireLines(t, got, "1  const A", "2  func f", "3-~5  const (2): B, C")
}

func TestOutlineGroupKeepsKindsAndParentsApart(t *testing.T) {
	out := tagLine("PHP", "class", "C", 1, `, "end": 5`) +
		tagLine("PHP", "define", "X", 2, scoped("C", "class")) +
		tagLine("PHP", "define", "Y", 7, "") +
		tagLine("PHP", "variable", "g", 8, "")
	requireLines(t, estimateText(t, 8, out), "2-~4    define X", "7  define Y", "8  variable g")
}

func TestOutlineGroupsConstantsInOneClass(t *testing.T) {
	out := tagLine("PHP", "class", "C", 1, `, "end": 6`) +
		tagLine("PHP", "define", "X", 2, scoped("C", "class")) +
		tagLine("PHP", "define", "Y", 3, scoped("C", "class"))
	requireLines(t, estimateText(t, 6, out), "2-~5    define (2): X, Y")
}

func TestOutlineNeverGroupsFields(t *testing.T) {
	out := tagLine("TypeScript", "class", "A", 1, `, "end": 4`) +
		tagLine("TypeScript", "method", "m", 2, scoped("A", "class")) +
		tagLine("TypeScript", "method", "n", 3, scoped("A", "class"))
	requireLines(t, estimateText(t, 4, out), "2    method m", "3    method n")
}

func TestOutlineDropsImportKindsPerLanguage(t *testing.T) {
	for _, c := range []struct{ lang, kind string }{
		{"Go", "packageName"}, {"Python", "namespace"}, {"Python", "unknown"}, {"PHP", "alias"}, {"Rust", kindImport},
	} {
		got := estimateText(t, 4, tagLine(c.lang, c.kind, "imp", 2, ""))
		if !strings.Contains(got, "0 symbols") || strings.Contains(got, "imp") {
			t.Errorf("%s %s listed:\n%s", c.lang, c.kind, got)
		}
	}
	// A TypeScript alias is a type declaration and stays.
	if got := estimateText(t, 4, tagLine("TypeScript", "alias", "Id", 2, "")); !strings.Contains(got, "alias Id") {
		t.Errorf("TypeScript alias dropped:\n%s", got)
	}
}

func TestOutlineEstimateStopsAtADroppedImport(t *testing.T) {
	out := tagLine("Python", "variable", "X", 1, "") + tagLine("Python", "unknown", "d", 3, "") +
		tagLine("Python", "function", "f", 5, `, "end": 6`)
	requireLines(t, estimateText(t, 6, out), "1-~2  variable X", "5-6  function f")
}

func TestOutlineImportAfterTheNextSymbolDoesNotMoveTheEstimate(t *testing.T) {
	out := tagLine("Python", "variable", "X", 1, "") + tagLine("Python", "function", "f", 3, `, "end": 4`) +
		tagLine("Python", "unknown", "d", 5, "")
	requireLines(t, estimateText(t, 6, out), "1-~2  variable X", "3-4  function f")
}

func TestOutlineImportCutsTheLastMemberOfAGroup(t *testing.T) {
	out := tagLine("Python", "variable", "A", 1, "") + tagLine("Python", "variable", "B", 2, "") +
		tagLine("Python", "unknown", "d", 4, "") + tagLine("Python", "function", "f", 6, `, "end": 7`)
	requireLines(t, estimateText(t, 7, out), "1-~3  variable (2): A, B", "6-7  function f")
}

func funcsUpTo(n int) string {
	var b strings.Builder
	for i := 1; i <= n; i++ {
		b.WriteString(tagLine("Go", "func", fmt.Sprintf("f%d", i), i, fmt.Sprintf(`, "end": %d`, i)))
	}
	return b.String()
}

func TestOutlineMoreNoteCountsSymbolsOfAGroupPastTheCap(t *testing.T) {
	out := funcsUpTo(outlineMaxLines)
	for i := 1; i <= 10; i++ {
		out += goConst(fmt.Sprintf("c%d", i), outlineMaxLines+i)
	}
	got := estimateText(t, outlineMaxLines+10, out)
	requireLines(t, got, fmt.Sprintf(outlineMore, 10))
	if strings.Contains(got, "const") {
		t.Errorf("group printed past the cap:\n%s", got)
	}
}

func TestOutlineRunAtTheCapIsPrintedWholeAndTheRestIsCounted(t *testing.T) {
	n := outlineMaxLines - 1
	out := funcsUpTo(n) + goConst("A", n+1) + goConst("B", n+2) + goConst("C", n+3) +
		tagLine("Go", "func", "g", n+4, fmt.Sprintf(`, "end": %d`, n+4)) +
		goConst("D", n+5) + goConst("E", n+6) + goConst("F", n+7) + goConst("G", n+8)
	got := estimateText(t, n+8, out)
	requireLines(t, got, fmt.Sprintf("%d-%d  const (3): A, B, C", n+1, n+3), fmt.Sprintf(outlineMore, 5))
	if strings.Contains(got, "func g") || strings.Contains(got, "D,") {
		t.Errorf("entries past the cap printed:\n%s", got)
	}
}

func TestOutlineGoPrefixIsStrippedOnlyInGo(t *testing.T) {
	out := tagLine("Go", "func", "Start", 3, scoped("main.Server", "struct")+`, "end": 4`) +
		tagLine("Rust", "function", "g", 6, scoped("a.b", "module")+`, "end": 7`)
	requireLines(t, estimateText(t, 8, out), "3-4  func Server.Start", "6-7  function a.b.g")
}

func TestOutlineSingleLineRangeIsOneNumber(t *testing.T) {
	got := estimateText(t, 5, tagLine("Go", "func", "f", 3, `, "end": 3`))
	requireLines(t, got, "3  func f")
}
