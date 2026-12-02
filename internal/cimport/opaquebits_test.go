// Why: an opaque record's bytes are a public field that safe code writes,
// and in a union every member's getter reads the same bytes, so a getter
// must never return a value whose bits Mk does not check: a callable fn
// (a C function pointer) or a bool that is not 0 or 1.
//
// What: TestCImport_OpaqueGetterBits, over a union whose members are a function pointer (plain and typedef'd), an array of them,
// a _Bool, an array of _Bool, a struct holding a _Bool and an int, and a
// packed union whose members its alignment does not align.
//
// How: translates the header for both 64-bit targets and checks each getter's
// result type and body and each setter's parameter type in the binding.

package cimport

import (
	"strings"
	"testing"
)

const opaqueBitsHeader = `typedef int (*cb_t)(int);
struct WithBool { _Bool flag; int n; };
struct WithFn { cb_t f; int n; };
union U {
  int i;
  cb_t cb;
  int (*raw)(int);
  cb_t cbs[2];
  _Bool b;
  _Bool bs[4];
  struct WithBool wb;
  struct WithFn wf;
  long long ll;
};
#pragma pack(push, 1)
union P { char c[9]; cb_t cb; _Bool b; cb_t cbs[2]; };
#pragma pack(pop)
`

func TestCImport_OpaqueGetterBits(t *testing.T) {
	for _, target := range []string{"x86_64-windows", "x86_64-linux"} {
		t.Run(target, func(t *testing.T) {
			res := translate(t, target, map[string]string{"o.h": opaqueBitsHeader}, Import{Name: "o", Headers: []string{"o.h"}})
			text := res.Modules[0]
			at := func(rec, typ string, off string) string {
				return "raw.PtrCast[u8, " + typ + "](raw.Offset(raw.PtrCast[" + rec + ", u8](raw.Of(self)), " + off + "))"
			}
			wantLines(t, text,
				// An int: unchanged.
				"export U.I(&self): i32 {", "return raw.Read("+at("U", "i32", "0")+")",
				"export U.SetI(mut self, v: i32) {",
				// A function pointer reads as its address; it is stored typed.
				"export U.Cb(&self): uint {", "return raw.Read("+at("U", "uint", "0")+")",
				"export U.SetCb(mut self, v: CbT) {",
				"export U.Raw(&self): uint {", "return raw.Read("+at("U", "uint", "0")+")",
				"export U.SetRaw(mut self, v: ?fn(i32): i32) {",
				"export U.Cbs(&self): [2]uint {", "return raw.Read("+at("U", "[2]uint", "0")+")",
				"export U.SetCbs(mut self, v: [2]CbT) {",
				// A bool reads its byte and compares it with 0.
				"export U.B(&self): bool {", "return raw.Read("+at("U", "u8", "0")+") != 0",
				"export U.SetB(mut self, v: bool) {",
				// An array of bool reads as bytes.
				"export U.Bs(&self): [4]u8 {", "return raw.Read("+at("U", "[4]u8", "0")+")",
				"export U.SetBs(mut self, v: [4]bool) {",
				// A struct holding a bool has a setter only.
				"export U.SetWb(mut self, v: WithBool) {",
				// A struct holding a function pointer is returned whole: its
				// field read is the C function pointer rule's.
				"export U.Wf(&self): WithFn {",
				"export U.SetWf(mut self, v: WithFn) {",
				"export U.Ll(&self): i64 {",
				// Unaligned: the address is copied as bytes.
				"export P.Cb(&self): uint {", "raw.Copy[u8]", "return raw.Read(raw.PtrCast[[1]u64, uint](raw.OfMut(mut b)))",
				"export P.SetCb(mut self, v: CbT) {",
				"export P.B(&self): bool {", "return raw.Read("+at("P", "u8", "0")+") != 0",
				"export P.Cbs(&self): [2]uint {", "raw.Copy[u8]", "return raw.Read(raw.PtrCast[[2]u64, [2]uint](raw.OfMut(mut b)))",
				"export P.SetCbs(mut self, v: [2]CbT) {",
			)
			for _, bad := range []string{"export U.Wb(&self)", "(&self): CbT {", "(&self): ?fn(", "(&self): [2]CbT {", "(&self): [4]bool {"} {
				if strings.Contains(text, bad) {
					t.Errorf("binding has %q\n%s", bad, text)
				}
			}
			found := false
			for _, s := range res.Stats[0].SkippedDecls {
				if s.Name == "U.wb" && s.Kind == "member getter" && s.Reason == "member getter: holds bool" {
					found = true
				}
			}
			if !found {
				t.Errorf("skipped declarations lack U.wb's getter: %+v", res.Stats[0].SkippedDecls)
			}
		})
	}
}
