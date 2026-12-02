// Why: the layout trailer probes each typedef an aligned attribute is
// written on, after the whole unit, so what the unit leaves behind (a
// #pragma pack still in force, a macro spelling the typedef's name, a
// typedef of an incomplete record) must not move or break the probe.
// What: TestCImport_AlignedTypedefTrailer, on the Windows and GNU layouts:
// a raised typedef read under an open #pragma pack(1) and one a macro
// names still bind as `align(16) struct`s; an aligned typedef of an
// incomplete record, which Clang cannot lay out, stays an alias that
// pointers use; a typedef of an unnamed union aligned over its size is
// skipped, and the union binds under its own name; the translation succeeds.
// How: translates the header through clang and checks the Mk lines and the
// skipped reasons.

package cimport

import "testing"

const alignedTypedefTrailerHeader = `struct S4 { int a, b, c, d; };
typedef struct S4 V4T __attribute__((aligned(16)));
typedef struct S4 W4T __attribute__((aligned(16)));
#define W4T int
struct Opaque;
typedef struct Opaque OT __attribute__((aligned(16)));
typedef __attribute__((aligned(16))) union { int i; float f; } U16;
int o_use(OT *o, struct S4 *s);
#pragma pack(1)
`

func TestCImport_AlignedTypedefTrailer(t *testing.T) {
	for _, target := range []string{"x86_64-windows", "x86_64-linux"} {
		t.Run(target, func(t *testing.T) {
			res := translate(t, target, map[string]string{"at.h": alignedTypedefTrailerHeader}, Import{Name: "at", Headers: []string{"at.h"}})
			text := res.Modules[0]
			wantLines(t, text,
				"// C: typedef struct S4 V4T\n// 16 bytes, align 16, over its type's 4: a struct holding the type\nexport align(16) struct V4t {\n    export value: S4\n}",
				"export align(16) struct W4t {\n    export value: S4\n}",
				"export type Ot = Opaque",
				"export struct U16Union {\n    export bytes: [1]u32\n}",
				"export extern o_use(o: *Ot, s: *S4): i32",
			)
			for _, s := range res.Stats[0].SkippedDecls {
				if s.Name == "U16" && s.Reason == "over-aligned typedef" {
					return
				}
			}
			t.Errorf("U16 (4 bytes, align 16) is not skipped as an over-aligned typedef\n%s", text)
		})
	}
}
