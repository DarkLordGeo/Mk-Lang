// Why: an imported callee's clause can name another module's item through
// its file's import (`lim.Lim`); a caller that binds a different module to
// the same word spells the same text but means another item, and must not
// meet the demand with it.
// What: TestRestateImportBinding.
// How: three or four modules (lim and other each export a Lim, lib's
// clause reads lim.Lim, app restates it); compares codes, from source and
// with lib loaded from its interface.

package check

import (
	"bytes"
	"strings"
	"testing"
)

func TestRestateImportBinding(t *testing.T) {
	t.Parallel()
	const lim = "export const Lim: int = 4\n"
	const other = "export const Lim: int = 100\n"
	const lib = "import lim\n\nexport At[const N: int](): int\n\trequires N >= 0 && N < lim.Lim {\n\treturn N\n}\n"
	const libAlias = "import lim = other\n\nexport At[const N: int](): int\n\trequires N >= 0 && N < lim.Lim {\n\treturn N\n}\n"
	const libBoth = "import lim\nimport other\n\nexport At[const N: int](): int\n\trequires N >= 0 && N < lim.Lim {\n\treturn N\n}\n"
	const fwd = "Fwd[const J: int](): int\n\trequires J >= 0 && J < lim.Lim {\n\treturn lib.At[J]()\n}\n"
	const prelude = "export At[const N: int](): int\n\trequires N >= 0 && N < Target.pointer_bytes {\n\treturn N\n}\n"
	for _, tc := range []struct {
		name, lib, app, want string
	}{
		{"another module bound to the word", lib, "import lib\nimport lim = other\n\n" + fwd, "E0706@6:9"},
		{"the same module", lib, "import lib\nimport lim\n\n" + fwd, ""},
		{"the callee's alias, another module here", libAlias, "import lib\nimport lim\n\n" + fwd, "E0706@6:9"},
		{"the callee's alias, the same module here", libAlias, "import lib\nimport lim = other\n\n" + fwd, ""},
		// Which of lib's two imports its word names is not in its
		// contract, so no caller can show it means the same.
		{"the callee imports both", libBoth, "import lib\nimport lim\n\n" + fwd, "E0706@6:9"},
		{"the callee imports both, the other one here", libBoth, "import lib\nimport lim = other\n\n" + fwd, "E0706@6:9"},
		{"a prelude item's field", prelude, "import lib\n\nFwd[const J: int](): int\n\trequires J >= 0 && J < Target.pointer_bytes {\n\treturn lib.At[J]()\n}\n", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			w := newWorld(t, true)
			w.withEval()
			w.add("lim", opt{}, lim)
			w.add("other", opt{}, other)
			w.add("lib", opt{}, tc.lib)
			b := w.add("app", opt{}, tc.app)
			ds := append(b.diags(), b.bodyDiags(t)...)
			if got := codes(w, ds); got != tc.want {
				t.Fatalf("diagnostics %q, want %q\n%s", got, tc.want, dump(w, ds))
			}
		})
	}
}

// TestRestateImportBindingLoaded: a callee loaded from its interface gives
// the caller the diagnostics a callee checked from source does.
func TestRestateImportBindingLoaded(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct{ name, app string }{
		{"another module", "import lib2\nimport lim2 = other2\n\nFwd[const J: int](): int\n\trequires J >= 0 && J < lim2.Lim {\n\treturn lib2.At[J]()\n}\n"},
		{"the same module", "import lib2\nimport lim2\n\nFwd[const J: int](): int\n\trequires J >= 0 && J < lim2.Lim {\n\treturn lib2.At[J]()\n}\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w, _ := loadWorld(t)
			l := w.add("lim2", opt{}, "export const Lim: int = 4\n")
			o := w.add("other2", opt{}, "export const Lim: int = 100\n")
			lib := w.add("lib2", opt{}, "import lim2\n\nexport At[const N: int](): int\n\trequires N >= 0 && N < lim2.Lim {\n\treturn N\n}\n")
			app := w.add("app", opt{stopBefore: true}, tc.app)
			want := checkApp(t, w, w.c, app)
			if strings.Contains(tc.name, "another") != bytes.Contains(want.json, []byte("E0706")) {
				t.Fatalf("from source: %s", want.json)
			}
			c2, _ := loadedChecker(t, w, w.core, w.mods["lib"].id, l.id, o.id, lib.id)
			got := checkApp(t, w, c2, app)
			if !bytes.Equal(got.json, want.json) {
				t.Errorf("diagnostics differ:\nSignatures: %s\nLoad:       %s", want.json, got.json)
			}
		})
	}
}
