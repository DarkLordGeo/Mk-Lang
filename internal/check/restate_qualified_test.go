// Why: an imported callee's clause spells `w.member` as text; whether w is
// one of its file's imports or a prelude name decides what a caller must
// restate, and which module a file binds w to is not in the callee's
// contract, so the verdict must not depend on the callee module's import
// list, which no read records.
// What: TestRestatePreludeWord, TestRestateImportListInvariant,
// TestRestateImportWordLoaded and TestRestateInvariantGenericStruct.
// How: small worlds of a lim (and other) module exporting the member, a lib
// callee and an app caller; compares diagnostic codes, from source and with
// the callees loaded from their interfaces.

package check

import (
	"bytes"
	"strings"
	"testing"
)

// TestRestatePreludeWord: a PascalCase word of an imported callee's clause
// (`Os.A`) is a prelude name, never an import binding (E0207), even when a
// module the callee imports has an item named as its member.
func TestRestatePreludeWord(t *testing.T) {
	t.Parallel()
	const lim = "export const A: Os = Os.A\n"
	const lib = "import lim\n\nexport At[const N: int](): int\n\trequires N > 0 || Target.os == Os.A {\n\treturn 100 / N\n}\n\nexport K(): Os {\n\treturn lim.A\n}\n"
	const libTarget = "import lim\n\nexport At[const N: int](): int\n\trequires N > 0 && N < Target.pointer_bytes {\n\treturn N\n}\n\nexport K(): Os {\n\treturn lim.A\n}\n"
	fwd := func(clause, call string) string {
		return "Fwd[const J: int](): int\n\trequires " + clause + " {\n\treturn lib." + call + "\n}\n"
	}
	for _, tc := range []struct {
		name, lib, app, want string
	}{
		{"the caller names the import's item", lib, "import lib\nimport lim\n\n" + fwd("J > 0 || Target.os == lim.A", "At[J]()"), "E0706@6:9"},
		{"the caller names the prelude's", lib, "import lib\n\n" + fwd("J > 0 || Target.os == Os.A", "At[J]()"), ""},
		{"the caller names the prelude's beside the import", lib, "import lib\nimport lim\n\n" + fwd("J > 0 || Target.os == Os.A", "At[J]()") + "\nG(): Os {\n\treturn lim.A\n}\n", ""},
		{"a universe word with a member", libTarget, "import lib\n\n" + fwd("J > 0 && J < Target.pointer_bytes", "At[J]()"), ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			w := newWorld(t, true)
			w.withEval()
			w.add("lim", opt{}, lim)
			w.add("lib", opt{}, tc.lib)
			b := w.add("app", opt{}, tc.app)
			ds := append(b.diags(), b.bodyDiags(t)...)
			if got := codes(w, ds); got != tc.want {
				t.Fatalf("diagnostics %q, want %q\n%s", got, tc.want, dump(w, ds))
			}
		})
	}
}

// TestRestateImportListInvariant: the verdict on a restated `lim.Lim` of an
// imported callee is the same whatever else the callee's module imports, so
// a cached caller, whose reads do not cover that list, agrees with a cold
// check after the callee adds or drops an import.
func TestRestateImportListInvariant(t *testing.T) {
	t.Parallel()
	const at = "export At[const N: int](): int\n\trequires N >= 0 && N < lim.Lim {\n\treturn N\n}\n"
	libs := map[string]string{
		"lim only":          "import lim\n\n" + at,
		"lim and other":     "import lim\nimport other\n\n" + at + "\nexport Big(): int {\n\treturn other.Lim\n}\n",
		"lim and unrelated": "import lim\nimport spare\n\n" + at + "\nexport Big(): int {\n\treturn spare.Cap\n}\n",
		"lim aliased":       "import lim = other\n\n" + at,
	}
	apps := map[string]string{
		"binds lim":   "import lib\nimport lim\n\nFwd[const J: int](): int\n\trequires J >= 0 && J < lim.Lim {\n\treturn lib.At[J]()\n}\n",
		"binds other": "import lib\nimport lim = other\n\nFwd[const J: int](): int\n\trequires J >= 0 && J < lim.Lim {\n\treturn lib.At[J]()\n}\n",
	}
	for an, app := range apps {
		verdicts := map[string]string{}
		for ln, lib := range libs {
			w := newWorld(t, true)
			w.withEval()
			w.add("lim", opt{}, "export const Lim: int = 4\n")
			w.add("other", opt{}, "export const Lim: int = 100\n")
			w.add("spare", opt{}, "export const Cap: int = 1\n")
			w.add("lib", opt{}, lib)
			b := w.add("app", opt{}, app)
			ds := append(b.diags(), b.bodyDiags(t)...)
			verdicts[ln] = codes(w, ds)
			if verdicts[ln] != "E0706@6:9" {
				t.Errorf("app %s, lib %s: diagnostics %q, want E0706@6:9\n%s", an, ln, verdicts[ln], dump(w, ds))
			} else if msg := dump(w, ds); !strings.Contains(msg, "cannot be judged") {
				t.Errorf("app %s, lib %s: E0706 is not the unjudgeable one\n%s", an, ln, msg)
			}
		}
	}
}

// TestRestateImportWordLoaded: a callee loaded from its interface gives a
// caller the verdict the callee checked from source does, for a prelude
// word and for an import's word.
func TestRestateImportWordLoaded(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct{ name, lib, app, want string }{
		{"an import's word", "import lim2\n\nexport At[const N: int](): int\n\trequires N >= 0 && N < lim2.Lim {\n\treturn N\n}\n",
			"import lib2\nimport lim2\n\nFwd[const J: int](): int\n\trequires J >= 0 && J < lim2.Lim {\n\treturn lib2.At[J]()\n}\n", "E0706"},
		{"a prelude word", "import lim2\n\nexport At[const N: int](): int\n\trequires N > 0 || Target.os == Os.A {\n\treturn N\n}\n\nexport K(): int {\n\treturn lim2.Lim\n}\n",
			"import lib2\n\nFwd[const J: int](): int\n\trequires J > 0 || Target.os == Os.A {\n\treturn lib2.At[J]()\n}\n", ""},
		{"a prelude word, the caller names the import", "import lim2\n\nexport At[const N: int](): int\n\trequires N > 0 || Target.os == Os.A {\n\treturn N\n}\n\nexport K(): int {\n\treturn lim2.Lim\n}\n",
			"import lib2\nimport lim2\n\nFwd[const J: int](): int\n\trequires J > 0 || Target.os == lim2.A {\n\treturn lib2.At[J]()\n}\n", "E0706"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w, _ := loadWorld(t)
			l := w.add("lim2", opt{}, "export const Lim: int = 4\nexport const A: Os = Os.A\n")
			lib := w.add("lib2", opt{}, tc.lib)
			app := w.add("app", opt{stopBefore: true}, tc.app)
			want := checkApp(t, w, w.c, app)
			if (tc.want != "") != bytes.Contains(want.json, []byte("E0706")) {
				t.Fatalf("from source, want %q: %s", tc.want, want.json)
			}
			c2, _ := loadedChecker(t, w, w.core, w.mods["lib"].id, l.id, lib.id)
			got := checkApp(t, w, c2, app)
			if !bytes.Equal(got.json, want.json) {
				t.Errorf("diagnostics differ:\nSignatures: %s\nLoad:       %s", want.json, got.json)
			}
		})
	}
}

// TestRestateInvariantGenericStruct: a struct invariant has nowhere to
// restate a clause, so a generic struct's invariant that calls a function
// whose clause reads the struct's const generic is not judged at the
// struct's instances; a non-generic invariant whose call is false for its
// known argument is E0706 as any call is.
func TestRestateInvariantGenericStruct(t *testing.T) {
	t.Parallel()
	const check = "Check[const K: int](): bool\n\trequires K > 0 {\n\treturn true\n}\n\n"
	for _, tc := range []struct{ name, src, want string }{
		{"generic struct", check + "struct Buf[const N: int] {\n\tn: int\n\tinvariant Check[N]()\n}\n\nF(): int {\n\tb := Buf[0](n: 1)\n\treturn b.n\n}\n", ""},
		{"generic struct, a good instance", check + "struct Buf[const N: int] {\n\tn: int\n\tinvariant Check[N]()\n}\n\nF(): int {\n\tb := Buf[2](n: 1)\n\treturn b.n\n}\n", ""},
		{"known argument", check + "struct Lit {\n\tn: int\n\tinvariant Check[0]()\n}\n\nF(): int {\n\tb := Lit(n: 1)\n\treturn b.n\n}\n", "E0706@8:12"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			w := newWorld(t, true)
			w.withEval()
			b := w.add("app", opt{}, tc.src)
			ds := append(b.diags(), b.bodyDiags(t)...)
			if got := codes(w, ds); got != tc.want {
				t.Fatalf("diagnostics %q, want %q\n%s", got, tc.want, dump(w, ds))
			}
		})
	}
}
