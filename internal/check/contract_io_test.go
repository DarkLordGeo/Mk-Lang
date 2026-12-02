// Why: a contract predicate may call only functions that cannot reach an
// Io; an Io wrapped in a struct, an optional, a record, an array or a
// generic argument reaches it as surely as a bare one.
// What: TestContractIoWrapped (E0101 for each wrapping, clean for types
// that hold none) and TestContractIoCrossModule (the fields read is
// recorded).
// How: checks small modules with runBodyCases, and one two-module build
// whose caller's read set is inspected.

package check

import (
	"strings"
	"testing"

	"mk/internal/types"
)

// ioPred is decls, then F(params, a: int) whose requires is pred: the
// clause starts at line lines(decls)+2, column 11.
func ioPred(decls, params, pred string) string {
	return decls + "F(" + params + ", a: int): int\n\trequires " + pred + "\n{\n\treturn a\n}\n"
}

func TestContractIoWrapped(t *testing.T) {
	t.Parallel()
	const ctx = "struct Ctx {\n\tio: Io\n}\n\n"
	const ready = " {\n\treturn true\n}\n\n"
	runBodyCases(t, []bodyCase{
		{"bare Io", ioPred("Ready(io: Io): bool"+ready, "io: Io", "Ready(io)"), "E0101@6:11"},
		{"a reference to Io", ioPred("Ready(io: &Io): bool"+ready, "io: Io", "Ready(&io)"), "E0101@6:11"},
		{"a struct field", ioPred(ctx+"Ready(c: &Ctx): bool"+ready, "c: &Ctx", "Ready(c)"), "E0101@10:11"},
		{"a struct by value", ioPred(ctx+"Ready(c: Ctx): bool"+ready, "c: Ctx", "Ready(c)"), "E0101@10:11"},
		{"a nested struct", ioPred(ctx+"struct Outer {\n\tc: Ctx\n\tn: int\n}\n\nReady(o: &Outer): bool"+ready, "o: &Outer", "Ready(o)"), "E0101@15:11"},
		{"an optional", ioPred("Ready(o: ?Io): bool"+ready, "o: ?Io", "Ready(o)"), "E0101@6:11"},
		{"a record", ioPred("Ready(r: (io: Io, n: int)): bool"+ready, "r: (io: Io, n: int)", "Ready(r)"), "E0101@6:11"},
		{"an array", ioPred("Ready(xs: [2]Io): bool"+ready, "xs: [2]Io", "Ready(xs)"), "E0101@6:11"},
		{"a slice", ioPred("Ready(xs: []Io): bool"+ready, "xs: []Io", "Ready(xs)"), "E0101@6:11"},
		{"an optional struct", ioPred(ctx+"Ready(c: ?Ctx): bool"+ready, "c: ?Ctx", "Ready(c)"), "E0101@10:11"},
		{"a generic argument", ioPred("struct Holder[T] {\n\tv: T\n}\n\nReady(h: &Holder[Io]): bool"+ready, "h: &Holder[Io]", "Ready(h)"), "E0101@10:11"},
		{"a raw container's argument", ioPred("Ready(b: &Box[Io]): bool"+ready, "b: &Box[Io]", "Ready(b)"), "E0101@6:11"},
		{"a generic struct's own field", ioPred("struct W[T] {\n\tio: Io\n\tv: T\n}\n\nReady(w: &W[int]): bool"+ready, "w: &W[int]", "Ready(w)"), "E0101@11:11"},
		{"an enum payload", ioPred("enum Src {\n\tLive(io: Io)\n\tFake\n}\n\nReady(s: &Src): bool"+ready, "s: &Src", "Ready(s)"), "E0101@11:11"},
		{"a receiver", ioPred(ctx+"Ctx.Ready(&self): bool"+ready, "c: &Ctx", "c.Ready()"), "E0101@10:11"},
		{"a namespace call", ioPred(ctx+"Ctx.Ready(&self): bool"+ready, "c: &Ctx", "Ctx.Ready(c)"), "E0101@10:11"},
		{"an ensures", ctx + "Ready(c: &Ctx): bool" + ready + "F(c: &Ctx, a: int): int\n\tensures Ready(c)\n{\n\treturn a\n}\n", "E0101@10:10"},
		{"an invariant", "struct Ctx {\n\tio: Io\n\tinvariant Ready(self)\n}\n\nReady(c: &Ctx): bool" + ready, "E0101@3:12"},
		// No Io anywhere: still allowed.
		{"a plain struct", ioPred("struct P {\n\tn: int\n}\n\nReady(p: &P): bool"+ready, "p: &P", "Ready(p)"), ""},
		{"a plain generic argument", ioPred("struct Holder[T] {\n\tv: T\n}\n\nReady(h: &Holder[int]): bool"+ready, "h: &Holder[int]", "Ready(h)"), ""},
		{"a recursive type", ioPred("struct Tree {\n\tkids: List[Tree]\n\tn: int\n}\n\nReady(t: &Tree): bool"+ready, "t: &Tree", "Ready(t)"), ""},
		{"a raw pointer is not followed", ioPred("struct R {\n\tp: *Io\n}\n\nReady(r: &R): bool"+ready, "r: &R", "Ready(r)"), ""},
		{"Io beside, not passed", ioPred("Ready(n: int): bool"+ready, "io: Io", "Ready(a)"), ""},
	})
}

// TestContractIoCrossModule: another module's struct with a private Io
// field still holds an Io, and the caller records that it read the
// struct's fields.
func TestContractIoCrossModule(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct{ name, lib, call, want string }{
		{"private field", "export struct Ctx {\n\tio: Io\n}\n\nexport Ready(c: &Ctx): bool {\n\treturn true\n}\n", "lib.Ready(c)", "E0101@4:11"},
		{"method", "export struct Ctx {\n\tio: Io\n}\n\nexport Ctx.Ready(&self): bool {\n\treturn true\n}\n", "c.Ready()", "E0101@4:11"},
		{"generic wrapper", "export struct Ctx {\n\tn: int\n}\n\nexport struct Wrap[T] {\n\tv: T\n}\n\nexport Ready(w: &Wrap[Io]): bool {\n\treturn true\n}\n", "lib.Ready(w)", "E0101@4:11"},
		{"no Io", "export struct Ctx {\n\tn: int\n}\n\nexport Ready(c: &Ctx): bool {\n\treturn true\n}\n", "lib.Ready(c)", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			w := newWorld(t, true)
			w.add("lib", opt{}, tc.lib)
			param := "c: &lib.Ctx"
			if strings.Contains(tc.call, "(w)") {
				param = "w: &lib.Wrap[Io]"
			}
			b := checkBody(t, w, tc.want, "import lib\n\n"+ioPred("", param, tc.call))
			if tc.name != "private field" {
				return
			}
			found := false
			for _, id := range b.m.Units() {
				body := w.c.Check(b.m, id)
				for _, r := range body.Reads.Sorted() {
					if r.Kind == types.ReadFields && r.Key.String() == "lib.Ctx" {
						found = true
					}
				}
			}
			if !found {
				t.Fatalf("the predicate does not record reading lib.Ctx's fields")
			}
		})
	}
}
