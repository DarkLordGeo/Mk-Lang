// Why: a Direct value's register parts are spread back into memory at
// partStride offsets; a part placed at the wrong offset, or one whose width
// reads as zero, loses the bytes it carries with no diagnostic.
// What: TestDirectPartsCoverLeaves (on every target, for the C ABI and the
// internal ABI, as a parameter and as a result, every data byte of a
// multi-part Direct value lies inside one part at the offset codegen places
// it) and TestPartBitBytes (the width of every LLVM part type, <2 x float>
// included).
// How: the leaves of each type are read from the test layouts (tags,
// variant fields, struct fields, nested aggregates) and checked against
// the parts abi.Lower and abi.LowerInternal give.

package codegen

import (
	"fmt"
	"testing"

	"mk/internal/abi"
	"mk/internal/llvm"
	"mk/internal/types"
)

// partLeaf is one scalar of a value: bytes [off, off+size).
type partLeaf struct{ off, size uint64 }

// leavesOf appends the scalars of t at base: a tag, every variant's fields
// and every struct field, recursively.
func (e *testEnv) leavesOf(t types.TypeID, base uint64, out []partLeaf) []partLeaf {
	ty := e.tt.Get(t)
	switch ty.Kind {
	case types.KVoid, types.KNever:
		return out
	case types.KStr, types.KSlice, types.KMutSlice:
		return append(out, partLeaf{base, 8}, partLeaf{base + 8, 8})
	case types.KBool, types.KChar, types.KInt, types.KFloat, types.KIntPtr, types.KRef, types.KMut, types.KRawPtr, types.KFn:
		s, _ := e.sa(t)
		return append(out, partLeaf{base, s})
	}
	l := e.Layout(t)
	if l.HasTag && !l.Tag.Niche {
		out = append(out, partLeaf{base + l.Tag.Offset, uint64(l.Tag.Size)})
	}
	for _, v := range l.Variants {
		for _, f := range v.Fields {
			out = e.leavesOf(f.Type, base+f.Offset, out)
		}
	}
	for _, f := range l.Fields {
		out = e.leavesOf(f.Type, base+f.Offset, out)
	}
	return out
}

// partOffsetTypes are aggregates whose register parts are not all as wide as
// their stride: a 4-byte field alone in its eightbyte (align(8)), an E!T
// whose payload starts at 8, a high eightbyte of two f32s, an error whose
// payload ends in two f32s.
func partOffsetTypes(e *testEnv) map[string]types.TypeID {
	aligned := func(name string, align uint32, fields ...types.TypeID) types.TypeID {
		d := &types.StructDecl{Align: align}
		for i, f := range fields {
			d.Fields = append(d.Fields, types.FieldDecl{Name: e.in.Intern(fmt.Sprintf("f%d", i)), Type: f})
		}
		return e.tt.Named(e.item(name, types.KindStruct, d), nil)
	}
	af := aligned("AF", 8, types.F32)
	ai := aligned("AI", 8, types.I32)
	pf := e.structT("PF", types.F32, af)
	pi := e.structT("PI", types.I32, ai)
	fi := e.structT("FI", types.F32, ai)
	p3 := e.structT("P3", ai, ai, ai)
	w3 := aligned("W3", 8, types.I32, ai)
	v3 := e.structT("V3", types.F32, types.F32, types.F32)
	v4 := e.structT("V4", types.F32, types.F32, types.F32, types.F32)
	bad := e.errItem("Bad", types.Int)
	pt3 := e.errItem("Pt3", types.F32, types.F32, types.F32)
	badSet := e.tt.ErrorSet([]types.ErrorMember{{Item: bad}})
	pt3Set := e.tt.ErrorSet([]types.ErrorMember{{Item: pt3}})
	goneSet := e.tt.ErrorSet([]types.ErrorMember{{Item: e.errItem("Gone")}})
	return map[string]types.TypeID{
		"AF": af, "AI": ai, "PF": pf, "PI": pi, "FI": fi, "P3": p3, "W3": w3, "V3": v3, "V4": v4,
		"Bad!AF":    e.tt.ErrorUnion(badSet, af),
		"Bad!AI":    e.tt.ErrorUnion(badSet, ai),
		"Bad!V3":    e.tt.ErrorUnion(badSet, v3),
		"Bad!W3":    e.tt.ErrorUnion(badSet, w3),
		"Bad!PF":    e.tt.ErrorUnion(badSet, pf),
		"Bad!F32":   e.tt.ErrorUnion(badSet, types.F32),
		"Pt3!void":  e.tt.ErrorUnion(pt3Set, types.Void),
		"Pt3!AI":    e.tt.ErrorUnion(pt3Set, ai),
		"Pt3 value": e.tt.ErrorSetType(pt3Set),
		"Gone!AF":   e.tt.ErrorUnion(goneSet, af),
		"Gone!AI":   e.tt.ErrorUnion(goneSet, ai),
		"Gone!V3":   e.tt.ErrorUnion(goneSet, v3),
		"Gone!W3":   e.tt.ErrorUnion(goneSet, w3),
		"Gone!PF":   e.tt.ErrorUnion(goneSet, pf),
	}
}

func TestDirectPartsCoverLeaves(t *testing.T) {
	t.Parallel()
	e := newTestEnv()
	tys := partOffsetTypes(e)
	multi := 0
	for _, target := range types.AllTargets() {
		for name, ty := range tys {
			size, _ := e.sa(ty)
			leaves := e.leavesOf(ty, 0, nil)
			lowerings := map[string]abi.Sig{
				"C":        abi.Lower(e.tt, e.Layout, target, []types.TypeID{ty}, 1, false, ty),
				"internal": abi.LowerInternal(e.tt, e.Layout, target, []types.TypeID{ty}, ty),
			}
			for lname, sig := range lowerings {
				for _, side := range []struct {
					what string
					sl   abi.Slot
				}{{"result", sig.Ret}, {"parameter", sig.Params[0]}} {
					sl := side.sl
					if sl.Kind != abi.Direct || len(sl.Parts) < 2 {
						continue
					}
					multi++
					where := fmt.Sprintf("%s %s %s %s (%d bytes, parts %v)", target.Name, lname, side.what, name, size, sl.Parts)
					stride := partStride(sl)
					for k, p := range sl.Parts {
						if uint64(p.Bytes) > stride {
							t.Errorf("%s: part %d is %d bytes, wider than the stride %d", where, k, p.Bytes, stride)
						}
					}
					if end := partBytes(sl); end < size && (end+7)/8*8 < size {
						t.Errorf("%s: the parts cover %d bytes of %d", where, end, size)
					}
					for _, l := range leaves {
						covered := false
						for k, p := range sl.Parts {
							off := stride * uint64(k)
							if l.off >= off && l.off+l.size <= off+uint64(p.Bytes) {
								covered = true
							}
						}
						if !covered {
							t.Errorf("%s: the leaf at %d (%d bytes) lies in no part at stride %d", where, l.off, l.size, stride)
						}
					}
				}
			}
		}
	}
	if multi == 0 {
		t.Fatal("no multi-part Direct slot was checked")
	}
}

func TestPartBitBytes(t *testing.T) {
	t.Parallel()
	m := llvm.NewModule("parts", types.X86_64Linux.LLVMTriple, "")
	for _, c := range []struct {
		ty   llvm.Type
		want uint64
	}{
		{m.I(8), 1}, {m.I(16), 2}, {m.I(32), 4}, {m.I(64), 8}, {m.I(128), 16},
		{m.Float(), 4}, {m.Double(), 8}, {m.Ptr(), 8},
		{m.Vector(2, m.Float()), 8},
	} {
		if got := partBitBytes(m, c.ty); got != c.want {
			t.Errorf("partBitBytes(%s) = %d, want %d", c.ty.String(), got, c.want)
		}
	}
}
