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
	// want are exact symbol lines (without the header and the notes) that must be listed.
	want []string
}

var realCases = []realCase{
	{"a.go", "Go", fixture(
		"package main", "", `import "fmt"`, "", "const Max = 3", "", "var count int", "",
		"type Server struct {", "\tName string", "}", "",
		"type Doer interface {", "\tDo(x int) error", "}", "",
		"func (s *Server) Start(a int, b string) error {", "\tvar local int", "\tfmt.Println(local)", "\treturn nil", "}", "",
		"func main() {", "}",
	), []string{
		"5  const Max", "7  var count", "9-11  struct Server", "13-15  interface Doer", "14    methodSpec Do(x int)",
		"17-21    func Start(a int, b string)", "23-24  func main()",
	}},
	{"a.ts", "TypeScript", fixture(
		`import { x } from "y";`, "interface Foo {", "  bar(): void;", "}", "export class Greeter {", `  name: string = "a";`,
		"  constructor(n: string) {}", "  greet(msg: string): string {", "    const loc = 1;", "    return msg;", "  }", "}",
		"enum Color { Red, Green }", "type Id = number;", "export function top(a: number): void {", "}",
		"const arrow = (a: number) => a;",
	), []string{
		"2  interface Foo", "3    method bar", "5  class Greeter", "7    method constructor", "8    method greet",
		"13  enum Color", "14  alias Id", "15  function top", "17  constant arrow",
	}},
	{"a.js", "JavaScript", fixture(
		"const K = 1;", "class A {", "  m(x) {", "    return x;", "  }", "}", "function f(a, b) {", "  var l = 1;", "}", "const g = () => 1;",
	), []string{"1  constant K", "2  class A", "3    method m(x)", "7  function f(a, b)", "10  function g()"}},
	{"a.php", "PHP", fixture(
		"<?php", "namespace App;", `use Foo\Bar;`, "interface I { public function x(); }", "trait T { function t() {} }",
		"class C extends B {", "  const X = 1;", "  public $p;", "  public function m($a, $b = 1) {", "    $loc = 1;", "  }", "}",
		"function top($z) {", "}",
	), []string{
		"4  interface I", "4    function x()", "5  trait T", "5    function t()", "6  class C", "7    define X",
		"9    function m($a, $b = 1)", "13  function top($z)",
	}},
	{"a.py", "Python", fixture(
		"import os", "", "X = 1", "", "class A:", "    y = 2", "    def m(self, a):", "        z = 1", "        return z", "",
		"    class Inner:", "        def q(self):", "            pass", "", "def top(a, b=1):", "    pass",
	), []string{
		"3  variable X", "5-13  class A", "7-9    member m(self, a)", "11-13    class Inner", "12-13      member q(self)",
		"15-16  function top(a, b=1)",
	}},
	{"a.rs", "Rust", fixture(
		"use std::io;", "const MAX: u32 = 1;", "static S: u32 = 2;", "struct P { x: i32 }", "enum E { A, B }", "trait T { fn t(&self); }",
		"impl P {", "    fn new(x: i32) -> P {", "        let l = 1;", "        P { x }", "    }", "}", "impl T for P {", "    fn t(&self) {}", "}",
		"mod m {", "    pub fn inner() {}", "}", "fn top(a: i32) -> i32 { a }", "type Alias = i32;",
	), []string{
		"2  constant MAX", "3  variable S", "4  struct P", "5  enum E", "6  interface T", "6    method t(&self)", "7  implementation P",
		"8    method new(x: i32) -> P", "13  implementation P", "14    method t(&self)", "16  module m", "17    function inner()",
		"19  function top(a: i32) -> i32", "20  typedef Alias",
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
			if lines[len(lines)-1] != outlineStaleNote {
				t.Fatalf("last line %q", lines[len(lines)-1])
			}
			for _, w := range c.want {
				if !slices.Contains(lines, w) {
					t.Errorf("missing %q in\n%s", w, res.Text)
				}
			}
		})
	}
}
