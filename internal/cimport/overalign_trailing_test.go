// Why: the common way to over-align a C record is an attribute after its
// closing brace (`struct T { ... } __attribute__((aligned(16)));`), and
// Clang applies it only once the record is complete; a binding read from a
// layout taken before then gives the record its fields' alignment and size,
// and every record holding it the wrong offsets, so C and Mk disagree on
// where the bytes are and a by-value call passes the wrong thing.
// What: TestCImport_OverAlignedTrailing (Windows and GNU layouts): a struct,
// a typedef of an unnamed struct, a union and a typedef of an unnamed union
// over-aligned by a trailing attribute, a typedef naming both a pointer to
// and an unnamed such struct, and a record holding one bind with C's
// alignment and size; a macro taking the size or alignment of one has C's
// value; none of them crosses a call by value.
// How: translates the header through clang and checks the Mk lines, the
// constants and the skipped reasons.

package cimport

import (
	"strings"
	"testing"
)

const overAlignTrailingHeader = `struct T1 { int a; } __attribute__((aligned(16)));
typedef struct { int a; } __attribute__((aligned(16))) T2;
struct T3 { int a, b; } __attribute__((aligned(64)));
struct T4 { char c; struct T1 t; };
union TU { int i; char c; } __attribute__((aligned(32)));
typedef union { int i; float f; } __attribute__((aligned(16))) TU2;
typedef struct { int a; } __attribute__((aligned(16))) *PTA, TA2;
typedef struct T5 { char c; T2 t2; struct T3 t3; } T5;
#define T1_SIZE sizeof(struct T1)
#define T4_SIZE sizeof(struct T4)
#define T3_ALIGN _Alignof(struct T3)
struct T1 t_make(int v);
int t_take(struct T1 v);
struct T4 t4_make(void);
int t_get(const struct T1 *p, const T2 *q, const struct T3 *r, const struct T4 *s);
int tu_get(const union TU *u, const TU2 *v, PTA p, const TA2 *q, const T5 *t);
`

func checkOverAlignedTrailing(t *testing.T, target string) {
	t.Helper()
	res := translate(t, target, map[string]string{"tr.h": overAlignTrailingHeader}, Import{Name: "tr", Headers: []string{"tr.h"}})
	text := res.Modules[0]
	wantLines(t, text,
		"// C: struct T1, 16 bytes, align 16\nexport align(16) struct T1 {\n    export a: i32\n}",
		"// C: struct (unnamed), 16 bytes, align 16\nexport align(16) struct T2 {\n    export a: i32\n}",
		"// C: struct T3, 64 bytes, align 64\nexport align(64) struct T3 {\n    export a: i32\n    export b: i32\n}",
		"// C: struct T4, 32 bytes, align 16\nexport struct T4 {\n    export c: u8\n    export t: T1\n}",
		"// C: union TU, 32 bytes, align 32: opaque, members through accessors\nexport align(32) struct Tu {\n    export bytes: [4]u64\n}",
		"// C: union (unnamed), 16 bytes, align 16: opaque, members through accessors\nexport align(16) struct Tu2 {\n    export bytes: [2]u64\n}",
		"// C: struct (unnamed), 16 bytes, align 16\nexport align(16) struct Ta2 {\n    export a: i32\n}",
		"export type Pta = *Ta2",
		"// C: struct T5, 128 bytes, align 64\nexport struct T5 {\n    export c: u8\n    export t2: T2\n    export t3: T3\n}",
		"export extern t_get(p: *T1, q: *T2, r: *T3, s: *T4): i32",
		"export extern tu_get(u: *Tu, v: *Tu2, p: Pta, q: *Ta2, t: *T5): i32",
		"export const T1Size: u64 = 16",
		"export const T4Size: u64 = 32",
		"export const T3Align: u64 = 64",
	)
	for _, bad := range []string{"t_make", "t_take", "t4_make", "align 4\n"} {
		if strings.Contains(text, bad) {
			t.Errorf("binding holds %q\n%s", bad, text)
		}
	}
	got := map[string]string{}
	for _, s := range res.Stats[0].SkippedDecls {
		got[s.Name] = s.Reason
	}
	for _, f := range []string{"t_make", "t_take", "t4_make"} {
		if got[f] != "over-aligned record, by value" {
			t.Errorf("%s skipped for %q, want %q", f, got[f], "over-aligned record, by value")
		}
	}
}

// TestCImport_OverAlignedTrailing: a trailing aligned attribute gives the
// binding C's layout on the Windows layout.
func TestCImport_OverAlignedTrailing(t *testing.T) {
	checkOverAlignedTrailing(t, "x86_64-windows")
}

// TestCImport_OverAlignedTrailingLinux: the same on the GNU layout.
func TestCImport_OverAlignedTrailingLinux(t *testing.T) {
	checkOverAlignedTrailing(t, "x86_64-linux")
}
