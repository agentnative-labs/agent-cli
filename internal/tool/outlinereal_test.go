package tool

import (
	"context"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func fixture(lines ...string) string { return strings.Join(lines, "\n") + "\n" }

type realCase struct {
	file, lang, source string
	// want are the exact symbol lines (without the header and the notes), in order.
	want []string
}

var realCases = []realCase{
	{"a.go", "Go", fixture(
		"package main", "", `import str "strings"`, "", "const Max = 3", "const Min = 1", "", "var count int", "",
		"type Server struct {", "\tName string", "}", "",
		"type Doer interface {", "\tDo(x int) error", "}", "",
		"func (s *Server) Start(a int, b string) error {", "\tvar local int", "\tprintln(local, str.ToLower(\"\"))", "\treturn nil", "}", "",
		"func main() {", "}",
	), []string{
		"5-~7  const (2): Max, Min", "8-~9  var count", "10-12  struct Server", "14-16  interface Doer", "15    methodSpec Do(x int)",
		"18-22  func Server.Start(a int, b string)", "24-25  func main()",
	}},
	{"a.ts", "TypeScript", fixture(
		`import { x } from "y";`, "interface Foo {", "  bar(): void;", "}", "export class Greeter {", `  name: string = "a";`,
		"  constructor(n: string) {}", "  greet(msg: string): string {", "    const loc = 1;", "    return msg;", "  }", "}",
		"enum Color { Red, Green }", "type Id = number;", "export function top(a: number): void {", "}",
		"const arrow = (a: number) => a;",
	), []string{
		"2-~4  interface Foo", "3-~4    method bar", "5-~12  class Greeter", "7    method constructor", "8-~12    method greet",
		"13  enum Color", "14  alias Id", "15-~16  function top", "17  constant arrow",
	}},
	{"a.js", "JavaScript", fixture(
		"const K = 1;", "class A {", "  m(x) {", "    return x;", "  }", "}", "function f(a, b) {", "  var l = 1;", "}", "const g = () => 1;",
	), []string{"1  constant K", "2-~6  class A", "3-~6    method m(x)", "7-~9  function f(a, b)", "10  function g()"}},
	{"a.php", "PHP", fixture(
		"<?php", "namespace App;", `use Foo\Bar;`, "interface I { public function x(); }", "trait T { function t() {} }",
		"class C extends B {", "  const X = 1;", "  public $p;", "  public function m($a, $b = 1) {", "    $loc = 1;", "  }", "}",
		"function top($z) {", "}",
	), []string{
		"4  interface I", "4    function x()", "5  trait T", "5    function t()", "6-~12  class C", "7-~8    define X",
		"9-~12    function m($a, $b = 1)", "13-~14  function top($z)",
	}},
	{"a.py", "Python", fixture(
		"import os", "from a import c as d", "X = 1", "", "class A:", "    y = 2", "    def m(self, a):", "        z = 1", "        return z", "",
		"    class Inner:", "        def q(self):", "            pass", "", "def top(a, b=1):", "    pass",
	), []string{
		"3-~4  variable X", "5-13  class A", "7-9    member m(self, a)", "11-13    class Inner", "12-13      member q(self)",
		"15-16  function top(a, b=1)",
	}},
	{"a.rs", "Rust", fixture(
		"use std::io;", "const MAX: u32 = 1;", "static S: u32 = 2;", "struct P { x: i32 }", "enum E { A, B }", "trait T { fn t(&self); }",
		"impl P {", "    fn new(x: i32) -> P {", "        let l = 1;", "        P { x }", "    }", "}", "impl T for P {", "    fn t(&self) {}", "}",
		"mod m {", "    pub fn inner() {}", "}", "fn top(a: i32) -> i32 { a }", "type Alias = i32;",
	), []string{
		"2  constant MAX", "3  variable S", "4  struct P", "5  enum E", "6  interface T", "6    method t(&self)", "7-~12  implementation P",
		"8-~12    method new(x: i32) -> P", "13-~15  implementation P", "14-~15    method t(&self)", "16-~18  module m",
		"17-~18    function inner()", "19  function top(a: i32) -> i32", "20  typedef Alias",
	}},
}

// The real Universal Ctags is used only when discovery finds it on this machine.
func TestOutlineWithRealCtags(t *testing.T) {
	if _, _, problem := FindCtags(nil); problem != "" {
		t.Skip(problem)
	}
	dir := t.TempDir()
	o := &Outline{Cwd: dir}
	for _, c := range realCases {
		t.Run(c.lang, func(t *testing.T) {
			writeTestFile(t, filepath.Join(dir, c.file), c.source)
			res := o.Run(context.Background(), Call{Args: []byte(fmt.Sprintf(`{"path":%q}`, c.file))})
			if res.IsError {
				t.Fatal(res.Text)
			}
			lines := strings.Split(res.Text, "\n")
			if !strings.HasPrefix(lines[0], fmt.Sprintf("%s (%s, %d lines, ", c.file, c.lang, strings.Count(c.source, "\n"))) {
				t.Fatalf("header %q", lines[0])
			}
			if lines[len(lines)-1] != outlineStaleNote || lines[len(lines)-2] != outlineEstimateNote {
				t.Fatalf("notes %q", lines[len(lines)-2:])
			}
			// The whole list is compared, so a leaked local or field fails too.
			if got := lines[1 : len(lines)-2]; !slices.Equal(got, c.want) {
				t.Errorf("symbols\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(c.want, "\n"))
			}
		})
	}
}
