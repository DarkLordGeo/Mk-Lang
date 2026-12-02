// Why: codegen spreads a Direct value's parts into memory at Slot.Stride;
// a stride taken from the parts' widths puts a 4-byte eightbyte at 4
// instead of 8 and loses the bytes it carries.
// What: TestPartStride (System V eightbytes and every x86_64 internal pair
// or triple at 8 whatever their width, an AAPCS64 HFA at its member size,
// an AAPCS64 composite at 8) and TestPartStrideInvariants (on every target,
// for the C and the internal lowering, no part is wider than the stride and
// PartsEnd is the last part's end).
// How: align(8) structs of one 4-byte field (their layouts set by hand, as
// the suite's parser has no align) put such a field alone in an eightbyte.

package abi

import (
	"fmt"
	"testing"

	"mk/internal/types"
)

// strideWorld declares the align(8) structs AF { x: f32 } and AI { x: i32 }
// and aggregates over them, with one row per type.
func strideWorld(t *testing.T) *world {
	t.Helper()
	w := newWorld()
	err := w.parse(`
error Nope
error Pt3 { a: f32, b: f32, c: f32 }
struct AF { x: f32 }
struct AI { x: i32 }
struct PF { a: f32, b: AF }
struct PI { a: i32, b: AI }
struct FI { a: f32, b: AI }
struct W3 { x: i32, y: AI }
struct V3 { a: f32, b: f32, c: f32 }
struct D2 { a: f64, b: f64 }
fn pf(PF) PF
fn pi(PI) PI
fn fi(FI) FI
fn v3(V3) V3
fn d2(D2) D2
fn err_af() Nope!AF
fn err_ai() Nope!AI
fn err_v3() Nope!V3
fn err_w3() Nope!W3
fn pt3() Pt3!void
`)
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"AF", "AI", "W3"} {
		id := w.tt.Named(w.names[name], nil)
		if _, ok := w.layouts[id]; ok {
			t.Fatalf("%s was laid out before its align(8) layout was set", name)
		}
		l := w.compute(id)
		l.Shape.Align = 8
		l.Shape.Size = alignUp(l.Shape.Size, 8)
		w.layouts[id] = l
	}
	return w
}

func (w *world) rowNamed(t *testing.T, name string) row {
	for _, r := range w.rows {
		if r.name == name {
			return r
		}
	}
	t.Fatalf("no row %s", name)
	return row{}
}

func TestPartStride(t *testing.T) {
	t.Parallel()
	w := strideWorld(t)
	type want struct {
		row      string
		internal bool
		result   bool
		parts    string
		stride   uint64
	}
	x64 := []want{
		{"pf", false, true, "[{1 4} {1 4}]", 8},
		{"pf", false, false, "[{1 4} {1 4}]", 8},
		{"pi", false, true, "[{0 4} {0 4}]", 8},
		{"fi", false, false, "[{1 4} {0 4}]", 8},
		{"v3", false, true, "[{2 8} {1 4}]", 8},
		{"err_af", false, true, "[{0 4} {1 4}]", 8},
		{"err_ai", false, true, "[{0 4} {0 4}]", 8},
		{"err_v3", false, true, "[{0 8} {2 8}]", 8},
		{"pt3", false, true, "[{0 8} {2 8}]", 8},
		// A 24-byte GP result returns in three registers, each part its own
		// width, eight bytes apart.
		{"err_w3", true, true, "[{0 4} {0 4} {0 4}]", 8},
	}
	cases := map[types.Target][]want{
		types.X86_64Linux:        x64,
		types.X86_64Macos:        x64,
		types.X86_64Freestanding: x64,
		types.X86_64Nutshell:     x64,
		types.X86_64Windows: {
			{"pf", true, true, "[{1 4} {1 4}]", 8},
			{"pi", true, false, "[{0 4} {0 4}]", 8},
			{"err_af", true, true, "[{0 4} {1 4}]", 8},
			{"err_v3", true, true, "[{0 8} {2 8}]", 8},
			{"pt3", true, true, "[{0 8} {2 8}]", 8},
			{"err_w3", true, true, "[{0 4} {0 4} {0 4}]", 8},
		},
	}
	arm := []want{
		{"v3", false, true, "[{1 4} {1 4} {1 4}]", 4},
		{"v3", false, false, "[{1 4} {1 4} {1 4}]", 4},
		{"d2", false, true, "[{1 8} {1 8}]", 8},
		{"pi", false, true, "[{0 8} {0 8}]", 8},
		{"err_af", false, true, "[{0 8} {0 8}]", 8},
		{"err_w3", true, true, "[{0 8} {0 8} {0 8}]", 8},
	}
	cases[types.Aarch64Linux] = arm
	cases[types.Aarch64Macos] = arm
	cases[types.Aarch64Nutshell] = arm
	for target, ws := range cases {
		for _, c := range ws {
			r := w.rowNamed(t, c.row)
			var sig Sig
			if c.internal {
				sig = LowerInternal(w.tt, w.layout, target, r.params, r.result)
			} else {
				sig = Lower(w.tt, w.layout, target, r.params, len(r.params), false, r.result)
			}
			sl := sig.Ret
			if !c.result {
				sl = sig.Params[0]
			}
			if got := fmt.Sprint(sl.Parts); sl.Kind != Direct || got != c.parts || sl.Stride != c.stride {
				t.Errorf("%s %s (internal %v, result %v): %s parts %s stride %d, want direct %s stride %d",
					target.Name, c.row, c.internal, c.result, sl.Kind, got, sl.Stride, c.parts, c.stride)
			}
		}
	}
}

func TestPartStrideInvariants(t *testing.T) {
	t.Parallel()
	for _, w := range []*world{loadSuite(t), strideWorld(t)} {
		for _, target := range types.AllTargets() {
			for _, r := range w.rows {
				sigs := []Sig{Lower(w.tt, w.layout, target, r.params, r.fixed, r.variadic, r.result)}
				if !r.variadic {
					sigs = append(sigs, LowerInternal(w.tt, w.layout, target, r.params, r.result), LowerTail(w.tt, w.layout, target, r.params, r.result))
				}
				for _, sig := range sigs {
					for i, sl := range append([]Slot{sig.Ret}, sig.Params...) {
						if sl.Kind != Direct {
							continue
						}
						if len(sl.Parts) > 1 && sl.Stride == 0 {
							t.Errorf("%s %s slot %d: %d parts and no stride", target.Name, r.name, i, len(sl.Parts))
						}
						for k, p := range sl.Parts {
							if len(sl.Parts) > 1 && uint64(p.Bytes) > sl.Stride {
								t.Errorf("%s %s slot %d: part %d of %d bytes over the stride %d", target.Name, r.name, i, k, p.Bytes, sl.Stride)
							}
						}
						if n := len(sl.Parts); sl.PartsEnd() != sl.PartOffset(n-1)+uint64(sl.Parts[n-1].Bytes) {
							t.Errorf("%s %s slot %d: PartsEnd %d", target.Name, r.name, i, sl.PartsEnd())
						}
					}
				}
			}
		}
	}
}
