// Why: an enum whose fixed type is _Bool binds as an alias of bool, so an
// opaque record's getter that read it raw would make a bool from any byte
// safe code wrote through another member, as a _Bool member would.
//
// What: TestCImport_OpaqueGetterEnumBool, over a union whose members are
// such an enum (by tag and through a typedef), an array of it, a struct
// holding one, and an enum with a fixed integer type and an array of it.
//
// How: translates the header for both 64-bit targets and checks each
// getter's result type and body and each setter's parameter type.

package cimport

import (
	"strings"
	"testing"
)

const opaqueEnumBoolHeader = `enum EB : _Bool;
typedef enum EB eb_t;
enum E8 : unsigned char { E8A, E8B };
struct WithEb { enum EB e; int n; };
struct WithE8 { enum E8 e; int n; };
union V {
  long long i;
  enum EB e;
  eb_t te;
  enum EB es[4];
  struct WithEb we;
  enum E8 k;
  enum E8 ks[2];
  struct WithE8 wk;
};
`

func TestCImport_OpaqueGetterEnumBool(t *testing.T) {
	for _, target := range []string{"x86_64-windows", "x86_64-linux"} {
		t.Run(target, func(t *testing.T) {
			res := translate(t, target, map[string]string{"o.h": opaqueEnumBoolHeader}, Import{Name: "o", Headers: []string{"o.h"}})
			text := res.Modules[0]
			at := func(typ string, off string) string {
				return "raw.PtrCast[u8, " + typ + "](raw.Offset(raw.PtrCast[V, u8](raw.Of(self)), " + off + "))"
			}
			wantLines(t, text,
				"export type Eb = bool",
				// The bool enum reads its byte and compares it with 0, by tag
				// and through the typedef; it is stored typed.
				"export V.E(&self): bool {", "return raw.Read("+at("u8", "0")+") != 0",
				"export V.SetE(mut self, v: Eb) {",
				"export V.Te(&self): bool {",
				"export V.SetTe(mut self, v: EbT) {",
				// An array of it reads as bytes.
				"export V.Es(&self): [4]u8 {", "return raw.Read("+at("[4]u8", "0")+")",
				"export V.SetEs(mut self, v: [4]Eb) {",
				// A struct holding it has a setter only.
				"export V.SetWe(mut self, v: WithEb) {",
				// An enum with a fixed integer type is read as that integer.
				"export V.K(&self): E8 {", "return raw.Read("+at("E8", "0")+")",
				"export V.Ks(&self): [2]E8 {",
				"export V.Wk(&self): WithE8 {",
			)
			for _, bad := range []string{"export V.We(&self)", "(&self): Eb {", "(&self): EbT {", "(&self): [4]Eb {"} {
				if strings.Contains(text, bad) {
					t.Errorf("binding has %q\n%s", bad, text)
				}
			}
			found := false
			for _, s := range res.Stats[0].SkippedDecls {
				if s.Name == "V.we" && s.Kind == "member getter" && s.Reason == "member getter: holds bool" {
					found = true
				}
			}
			if !found {
				t.Errorf("skipped declarations lack V.we's getter: %+v", res.Stats[0].SkippedDecls)
			}
		})
	}
}
