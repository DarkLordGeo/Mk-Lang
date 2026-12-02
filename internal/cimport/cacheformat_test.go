// Why: a C import's cache key states what the importer writes through
// formatVersion; once the importer reads record layouts after the whole
// unit, a binding stored by a format that read each one at its closing
// brace (a record over-aligned by an attribute after its brace at its
// fields' 4 bytes, and a function returning it bound by value) must never
// be served for the same request and identity.
// What: TestCache_AtTheBraceFormatMisses: an entry stored under the key of
// mk.cimport.v9, the last format that read layouts at the brace, is not
// loaded under Key, while the same entry stored under Key is; and the
// binding Translate writes has C's layout.
// How: translates a header with such a record, stores a binding with the
// brace's layout in a fresh store under each key, and loads by Key; keyAt
// is Key with the format as a parameter, checked against Key.

package cimport

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"mk/internal/cache"
	"mk/internal/source"
	"mk/internal/toolchain"
)

// atTheBraceFormat is the last cache format whose bindings took each
// record's layout at its closing brace.
const atTheBraceFormat = "mk.cimport.v9"

// atTheBraceBinding is what that format wrote for T1 and t_make.
const atTheBraceBinding = `// C: struct T1, 4 bytes, align 4
export struct T1 {
    export a: i32
}

// C: struct T1 t_make(int)
export extern t_make(v: i32): T1
`

// keyAt is Key under the cache format format.
func keyAt(format string, identity source.Hash, resourceDir string, r Request) source.Hash {
	h := source.NewHasher(format)
	h.Hash(identity)
	h.String(r.Target)
	h.String(toolchain.ClangTargetArg(r.Triple))
	h.String(resourceDir)
	h.Uvarint(uint64(len(r.Imports)))
	for _, im := range r.Imports {
		h.String(im.Name)
		for _, l := range [][]string{im.Headers, im.Defines, im.Macros} {
			h.Uvarint(uint64(len(l)))
			for _, s := range l {
				h.String(s)
			}
		}
	}
	for _, l := range [][]string{r.Include, r.Sysroot} {
		h.Uvarint(uint64(len(l)))
		for _, s := range l {
			h.String(s)
		}
	}
	return h.Sum()
}

// TestCache_AtTheBraceFormatMisses: a binding that format stored is not
// loaded, and only the format keeps it out.
func TestCache_AtTheBraceFormatMisses(t *testing.T) {
	t.Parallel()
	tl, rd := clangFor(t)
	dir := t.TempDir()
	header := "struct T1 { int a; } __attribute__((aligned(16)));\nstruct T4 { char c; struct T1 t; };\nstruct T1 t_make(int v);\n"
	if err := os.WriteFile(filepath.Join(dir, "p.h"), []byte(header), 0o644); err != nil {
		t.Fatal(err)
	}
	r := Request{Target: "x86_64-windows", Triple: ParseTriple("x86_64-windows"), Imports: []Import{{Name: "p", Headers: []string{"p.h"}}},
		Include: []string{dir}, WorkDir: filepath.Join(dir, ".work")}
	res, err := Translate(context.Background(), tl, rd, r)
	if err != nil {
		t.Fatal(err)
	}
	id := source.HashBytes("test", []byte("the same compiler"))
	if keyAt(formatVersion, id, rd, r) != Key(id, rd, r) {
		t.Fatal("keyAt is not Key")
	}
	st, err := cache.Open(t.TempDir(), cache.Options{})
	if err != nil {
		t.Fatal(err)
	}
	brace := *res
	brace.Modules = []string{atTheBraceBinding}
	Save(st, keyAt(atTheBraceFormat, id, rd, r), &brace)
	if got, ok := Load(st, Key(id, rd, r)); ok {
		t.Errorf("format %s loaded the binding %s stored:\n%s", formatVersion, atTheBraceFormat, got.Modules[0])
	}
	Save(st, Key(id, rd, r), &brace)
	if got, ok := Load(st, Key(id, rd, r)); !ok || got.Modules[0] != atTheBraceBinding {
		t.Errorf("the same entry stored under Key was not loaded (hit %v)", ok)
	}
	text := res.Modules[0]
	if !strings.Contains(text, "// C: struct T1, 16 bytes, align 16\nexport align(16) struct T1 {") || strings.Contains(text, "export extern t_make") {
		t.Errorf("the binding:\n%s", text)
	}
}
