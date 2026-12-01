// Why: LowerInternal may differ from the C ABI only where it means to: a
// Win64 two-INTEGER aggregate of 9 to 16 bytes, or an internal 17 to
// 24-byte GP-only aggregate result on x86-64 and AArch64.
// What: TestLowerInternal over the suite and TestLowerInternalRet3 for
// E![]T, E!mut []T, E!str, 3-scalar records, and negative bounds.
// How: each target's LowerInternal is compared with its Lower slot by slot,
// verifying C ABI Lower stays untouched and only intended internal slots
// become Direct.

package abi

import (
	"reflect"
	"testing"

	"mk/internal/types"
)

func TestLowerInternal(t *testing.T) {
	w := loadSuite(t)
	pairChanged := 0
	ret3Changed := 0
	for _, target := range types.Targets() {
		for _, r := range w.rows {
			if r.variadic {
				continue
			}
			c := Lower(w.tt, w.layout, target, r.params, r.fixed, false, r.result)
			in := LowerInternal(w.tt, w.layout, target, r.params, r.result)
			slots := append([]Slot{c.Ret}, c.Params...)
			islots := append([]Slot{in.Ret}, in.Params...)
			types_ := append([]types.TypeID{r.result}, r.params...)
			for i := range slots {
				if reflect.DeepEqual(slots[i], islots[i]) {
					continue
				}
				if i == 0 && slots[i].Kind == Indirect && slots[i].Size > 16 && slots[i].Size <= 24 {
					v := newView(w.tt, w.layout, target)
					_, okInt := v.flatIntAgg(types_[i])
					ok := okInt && slots[i].Align <= 8 && islots[i].Kind == Direct && len(islots[i].Parts) == 3
					for _, p := range islots[i].Parts {
						ok = ok && p.Class == types.RegInt
					}
					if !ok {
						t.Errorf("%s %s ret: internal %+v, C %+v", target.Name, r.name, islots[i], slots[i])
					}
					ret3Changed++
					continue
				}
				if target != types.X86_64Windows {
					t.Errorf("%s %s slot %d: internal %+v, C %+v: only Win64 pairs or 17..24B GP returns may differ", target.Name, r.name, i, islots[i], slots[i])
					continue
				}
				sv := sysvClassify(newView(w.tt, w.layout, types.X86_64Linux), types_[i])
				ok := slots[i].Kind == Indirect && slots[i].Size > 8 && slots[i].Size <= 16 && islots[i].Kind == Direct &&
					len(islots[i].Parts) == 2 && !sv.memory && sv.needSSE == 0 && reflect.DeepEqual(islots[i], sv.slot)
				for _, p := range islots[i].Parts {
					ok = ok && p.Class == types.RegInt
				}
				if !ok {
					t.Errorf("Win64 %s slot %d: internal %+v, C %+v, System V %+v", r.name, i, islots[i], slots[i], sv.slot)
				}
				pairChanged++
			}
		}
	}
	if pairChanged == 0 {
		t.Error("no suite row changed on Win64: the suite has no 16-byte integer pair")
	}
	if ret3Changed == 0 {
		t.Error("no suite row changed for 3-register return: the suite has no 17..24-byte GP result")
	}
}

func TestLowerInternalRet3(t *testing.T) {
	w := newWorld()
	err := w.parse(`
error Er1
error ErPay { code: i32 }
error ErBig { a: i64, b: i64 }
error ErTooBig { a: i64, b: i64, c: i64 }
struct Rec3I { a: i64, b: i64, c: i64 }
struct Rec3P { p: *u8, len: i64, cap: i64 }
struct Rec3F { a: i64, b: f64, c: i64 }
struct Rec2F { a: f64, b: f64 }
struct Big32 { a: i64, b: i64, c: i64, d: i64 }

fn ret_err_slice() Er1![]u8
fn ret_err_mut_slice() Er1!mut []i32
fn ret_err_str() Er1!str
fn ret_err_pay_str() ErPay!str
fn ret_err_big_str() ErBig!str
fn ret_rec3i(Rec3I) Rec3I
fn ret_rec3p(Rec3P) Rec3P

fn no_err_toobig() ErTooBig!str
fn no_rec3f() Rec3F
fn no_err_rec2f() Er1!Rec2F
fn no_big32() Big32
`)
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	wantDirect := map[string]bool{
		"ret_err_slice":     true,
		"ret_err_mut_slice": true,
		"ret_err_str":       true,
		"ret_err_pay_str":   true,
		"ret_err_big_str":   true,
		"ret_rec3i":         true,
		"ret_rec3p":         true,
	}
	for _, target := range types.Targets() {
		for _, r := range w.rows {
			c := Lower(w.tt, w.layout, target, r.params, len(r.params), false, r.result)
			in := LowerInternal(w.tt, w.layout, target, r.params, r.result)
			// C ABI must remain Indirect for every 17..24B non-HFA aggregate.
			if c.Ret.Kind != Indirect {
				t.Errorf("%s %s: C ABI Ret = %+v, want Indirect", target.Name, r.name, c.Ret)
			}
			// 24-byte struct parameters stay Indirect (3-reg ABI is return-only).
			for pi, p := range in.Params {
				if p.Kind != c.Params[pi].Kind {
					t.Errorf("%s %s param %d changed under LowerInternal: %+v vs C %+v", target.Name, r.name, pi, p, c.Params[pi])
				}
			}
			if wantDirect[r.name] {
				if in.Ret.Kind != Direct || len(in.Ret.Parts) != 3 {
					t.Errorf("%s %s: internal Ret = %+v, want Direct with 3 parts", target.Name, r.name, in.Ret)
					continue
				}
				for _, pt := range in.Ret.Parts {
					if pt.Class != types.RegInt {
						t.Errorf("%s %s: non-int part %+v", target.Name, r.name, pt)
					}
				}
				if r.name == "ret_err_pay_str" && target.Arch == types.ArchX64 && in.Ret.Parts[0].Bytes != 8 {
					t.Errorf("%s %s: error payload at offset 4 needs 8-byte part 0, got %d", target.Name, r.name, in.Ret.Parts[0].Bytes)
				}
				if target.Arch == types.ArchArm64 {
					for k, pt := range in.Ret.Parts {
						if pt.Bytes != 8 {
							t.Errorf("%s %s part %d: got %d bytes, want 8", target.Name, r.name, k, pt.Bytes)
						}
					}
				}
			} else if !reflect.DeepEqual(in.Ret, c.Ret) {
				t.Errorf("%s %s: internal Ret = %+v, want same as C %+v", target.Name, r.name, in.Ret, c.Ret)
			}
		}
	}
}
