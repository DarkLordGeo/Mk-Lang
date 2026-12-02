// Why: C records aligned over 8 bytes (`_Alignas(16)` members,
// `__attribute__((aligned(32)))`, SIMD-friendly vectors, cache-line
// padding) are common in real headers, and Mk's `align(n) struct` can
// state their layout, so a binding must give them that layout instead of
// an empty struct reachable only through a pointer.
// What: TestCImport_OverAligned (Windows and GNU layouts): a record whose
// fields lie at their natural offsets is an `align(n) struct` of its
// fields; one whose member alignment moves a field, and a union, is an
// opaque `align(n) struct` of bytes with accessors; a record holding one
// needs no clause of its own, under #pragma pack too (Clang keeps the
// member at its _Alignas offset); by value no such record crosses a call,
// behind a pointer it does. TestCImport_OverAlignedLimits: an alignment
// over Mk's 65,536 stays pointer-only.
// How: translates headers through clang and checks the Mk lines and the
// skipped reasons.

package cimport

import (
	"strings"
	"testing"
)

const overAlignHeader = `typedef struct V16 { _Alignas(16) float x; float y, z, w; } V16;
typedef struct __attribute__((aligned(32))) A32 { double d[2]; } A32;
typedef struct L64 { _Alignas(64) unsigned char line[64]; } L64;
typedef struct __attribute__((aligned(16))) { int a; } TA;
typedef struct Gap { char c; _Alignas(32) int x; } Gap;
union U32 { int i; _Alignas(32) char c; };
typedef struct Holder { int tag; A32 a; V16 v[2]; } Holder;
typedef struct Anon { int x; struct { _Alignas(16) int w; } in; } Anon;
#pragma pack(push, 1)
typedef struct PackV { char c; V16 v; } PackV;
#pragma pack(pop)
V16 oa_make(void);
float oa_sum(V16 v);
Holder oa_holder(void);
void oa_take_holder(Holder h);
float oa_sump(const V16 *v);
void oa_fill(Holder *h, Gap *g, union U32 *u, L64 *l, TA *t, Anon *n);
typedef void (*oa_visit)(V16 v);
typedef void (*oa_visitp)(const V16 *v);
`

func checkOverAligned(t *testing.T, target string) {
	t.Helper()
	res := translate(t, target, map[string]string{"oa.h": overAlignHeader}, Import{Name: "oa", Headers: []string{"oa.h"}})
	text := res.Modules[0]
	wantLines(t, text,
		"export align(16) struct V16 {\n    export x: f32\n    export y: f32\n    export z: f32\n    export w: f32\n}",
		"export align(32) struct A32 {\n    export d: [2]f64\n}",
		"export align(64) struct L64 {\n    export line: [64]u8\n}",
		"export align(16) struct Ta {\n    export a: i32\n}",
		"export align(32) struct Gap {\n    export bytes: [8]u64\n}",
		"export Gap.X(&self): i32 {",
		"export align(32) struct U32 {\n    export bytes: [4]u64\n}",
		"export U32.I(&self): i32 {",
		"export struct Holder {\n    export tag: i32\n    export a: A32\n    export v: [2]V16\n}",
		"export align(16) struct AnonIn {\n    export w: i32\n}",
		"export struct Anon {\n    export x: i32\n    export in_: AnonIn\n}",
		"struct PackV {\n    export c: u8\n    export v: V16\n}",
		"export extern oa_sump(v: *V16): f32",
		"export extern oa_fill(h: *Holder, g: *Gap, u: *U32, l: *L64, t: *Ta, n: *Anon)",
		"export type OaVisit = *void",
		"export type OaVisitp = ?fn(*V16)")
	for _, bad := range []string{"oa_make", "oa_sum(", "oa_holder", "oa_take_holder", "export struct V16 {\n}", "export struct A32 {\n}"} {
		if strings.Contains(text, bad) {
			t.Errorf("binding holds %q\n%s", bad, text)
		}
	}
	got := map[string]string{}
	for _, s := range res.Stats[0].SkippedDecls {
		got[s.Name] = s.Reason
	}
	for _, f := range []string{"oa_make", "oa_sum", "oa_holder", "oa_take_holder"} {
		if got[f] != "over-aligned record, by value" {
			t.Errorf("%s skipped for %q, want %q", f, got[f], "over-aligned record, by value")
		}
	}
}

// TestCImport_OverAligned: over-aligned records bind with their layout on
// the Windows layout.
func TestCImport_OverAligned(t *testing.T) {
	checkOverAligned(t, "x86_64-windows")
}

// TestCImport_OverAlignedLinux: the same on the GNU layout.
func TestCImport_OverAlignedLinux(t *testing.T) {
	checkOverAligned(t, "x86_64-linux")
}

// TestCImport_AlignedAtMost8: a record aligned at most 8 over its fields
// keeps its opaque binding of that alignment, and crosses calls by value.
func TestCImport_AlignedAtMost8(t *testing.T) {
	res := translate(t, "x86_64-windows", map[string]string{"e.h": `typedef struct __attribute__((aligned(8))) A8 { int v; } A8;
A8 e_make(void);
`}, Import{Name: "e", Headers: []string{"e.h"}})
	wantLines(t, res.Modules[0], "export struct A8 {\n    export bytes: [1]u64\n}", "export extern e_make(): A8")
	if strings.Contains(res.Modules[0], "align(8)") {
		t.Errorf("binding raises an alignment of 8\n%s", res.Modules[0])
	}
}

// TestCImport_OverAlignedLimits: an alignment Mk's align(n) cannot state
// (over 65,536) keeps the record behind a pointer, and the struct that
// holds it with it.
func TestCImport_OverAlignedLimits(t *testing.T) {
	res := translate(t, "x86_64-linux", map[string]string{"h.h": `typedef struct Huge { __attribute__((aligned(131072))) int v; } Huge;
typedef struct In { int n; Huge h; } In;
int h_ptr(Huge *h, In *i);
int h_val(Huge h);
`}, Import{Name: "h", Headers: []string{"h.h"}})
	text := res.Modules[0]
	wantLines(t, text, "export struct Huge {\n}", "export struct In {\n}", "export extern h_ptr(h: *Huge, i: *In): i32")
	if strings.Contains(text, "h_val") || strings.Contains(text, "align(131072)") {
		t.Errorf("binding binds Huge by value\n%s", text)
	}
}
