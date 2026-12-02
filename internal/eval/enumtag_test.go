// Why: a payload-free enum with a tag type converts to and from numbers, and
// a compile-time evaluation must give each conversion the value and the
// panic that code built from the same MIR gives at run time.
// What: TestEnumTagWidens, conversions from enums of every signed and
// unsigned tag width to i64, int and f64; TestCastToEnum, Cast[E](n) over
// tag-type bounds, sparse discriminants and negative tags, with its result
// read and unread.
// How: hand-built MIR bodies over enums declared with EnumDecl.Tag, so the
// evaluator builds the enum's type info from the declaration and its layout,
// run through w.call; results and panic codes are compared with the values
// native code gives (sign-extension by the tag type, PanicCast at the cast).

package eval

import (
	"fmt"
	"math"
	"testing"

	"mk/internal/mir"
	"mk/internal/types"
)

// taggedEnum declares a payload-free enum with tag type tag and these
// discriminants (bit patterns of the tag's width).
func (w *world) taggedEnum(name string, tag types.TypeID, discrs ...uint64) types.TypeID {
	d := &types.EnumDecl{Tag: tag}
	for i, ds := range discrs {
		d.Variants = append(d.Variants, types.VariantDecl{Name: w.in.Intern(fmt.Sprintf("V%d", i)), Discr: ds})
	}
	id := w.item("lib", name, types.KindEnum, d)
	return w.tab.Named(id, nil)
}

func TestEnumTagWidens(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	for i, c := range []struct {
		tag   types.TypeID
		discr uint64 // the variant's tag bits
		want  int64
	}{
		{types.I8, 0xff, -1},
		{types.I8, 0x80, -128},
		{types.I8, 0x7f, 127},
		{types.I16, 0xfed4, -300},
		{types.I32, 0xfffe7960, -100000},
		{types.I64, uint64(1<<64 - 5000000000), -5000000000},
		{types.Int, uint64(1<<64 - 2), -2},
		{types.U8, 0xff, 255},
		{types.U16, 0xfed4, 0xfed4},
		{types.U32, 0xfffe7960, 0xfffe7960},
	} {
		name := fmt.Sprintf("%s %#x", w.tab.TypeString(c.tag, nil), c.discr)
		e := w.taggedEnum(fmt.Sprintf("W%d", i), c.tag, 0, c.discr)
		for _, to := range []struct {
			ty   types.TypeID
			kind mir.CastKind
			want uint64
		}{
			{types.I64, mir.CastLossless, uint64(c.want)},
			{types.Int, mir.CastLossless, uint64(c.want)},
			{types.I64, mir.CastChecked, uint64(c.want)},
			{types.F64, mir.CastLossless, math.Float64bits(float64(c.want))},
		} {
			f := w.fn("lib", fmt.Sprintf("F%d_%d_%d", i, to.ty, to.kind), to.ty)
			x := w.body(f, to.ty)
			v := x.local(e)
			x.assign(0, lp(v), use(mir.Imm(e, c.discr)))
			x.assign(0, lp(0), mir.Rvalue{Kind: mir.RvCast, Cast: to.kind, A: cp(v), Type: to.ty})
			x.ret(0)
			x.done()
			r := w.call(w.evaluator(0), f, 0)
			if r.Err != nil {
				t.Errorf("%s to %s: %+v", name, w.tab.TypeString(to.ty, nil), r.Err)
				continue
			}
			got := types.LoadUint(w.consts.Get(r.Value).Bytes, 8)
			if got != to.want {
				t.Errorf("%s to %s (cast %d): %#x, want %#x", name, w.tab.TypeString(to.ty, nil), to.kind, got, to.want)
			}
		}
	}
}

func TestCastToEnum(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	s8 := w.taggedEnum("S8", types.I8, 0, 0xff, 0x80)
	s32 := w.taggedEnum("S32", types.I32, 0xfffe7960, 7)
	sparse := w.taggedEnum("Sparse", types.U16, 3, 40000)
	color := w.taggedEnum("Color", types.U8, 0, 4)
	for _, c := range []struct {
		name string
		to   types.TypeID
		from types.TypeID
		n    uint64 // the source bits, zero-extended from from's width
		pc   types.PanicCode
		want int64 // i64(the result) when pc is none
	}{
		{"int -1 to S8", s8, types.Int, uint64(1<<64 - 1), 0, -1},
		{"int -128 to S8", s8, types.Int, uint64(1<<64 - 128), 0, -128},
		{"int 0 to S8", s8, types.Int, 0, 0, 0},
		{"i16 -1 to S8", s8, types.I16, 0xffff, 0, -1},
		{"i8 -1 to S8", s8, types.I8, 0xff, 0, -1},
		{"int -2 to S8: no discriminant", s8, types.Int, uint64(1<<64 - 2), types.PanicCast, 0},
		{"int 1 to S8: no discriminant", s8, types.Int, 1, types.PanicCast, 0},
		{"int 255 to S8: outside i8", s8, types.Int, 255, types.PanicCast, 0},
		{"int -129 to S8: outside i8", s8, types.Int, uint64(1<<64 - 129), types.PanicCast, 0},
		{"int -100000 to S32", s32, types.Int, uint64(1<<64 - 100000), 0, -100000},
		{"int 4294867296 to S32: outside i32", s32, types.Int, 0xfffe7960, types.PanicCast, 0},
		{"int 40000 to Sparse", sparse, types.Int, 40000, 0, 40000},
		{"int 3 to Sparse", sparse, types.Int, 3, 0, 3},
		{"int 4 to Sparse: no discriminant", sparse, types.Int, 4, types.PanicCast, 0},
		{"int 0 to Sparse: no discriminant", sparse, types.Int, 0, types.PanicCast, 0},
		{"int -1 to Sparse: outside u16", sparse, types.Int, uint64(1<<64 - 1), types.PanicCast, 0},
		{"u8 4 to Color", color, types.U8, 4, 0, 4},
		{"u8 2 to Color: no discriminant", color, types.U8, 2, types.PanicCast, 0},
		{"u8 255 to Color: no discriminant", color, types.U8, 255, types.PanicCast, 0},
	} {
		for _, read := range []bool{true, false} {
			name := fmt.Sprintf("%s, read %v", c.name, read)
			f := w.fn("lib", "C "+name, types.I64)
			x := w.body(f, types.I64)
			v := x.local(c.to)
			x.assign(0, lp(v), mir.Rvalue{Kind: mir.RvCast, Cast: mir.CastChecked, A: mir.Imm(c.from, c.n), Type: c.to})
			if read {
				x.assign(0, lp(0), mir.Rvalue{Kind: mir.RvCast, Cast: mir.CastLossless, A: cp(v), Type: types.I64})
			} else {
				x.assign(0, lp(0), use(imm(types.I64, 1)))
			}
			x.ret(0)
			x.done()
			r := w.call(w.evaluator(0), f, 0)
			switch {
			case c.pc != 0:
				if r.Err == nil || r.Err.Kind != types.EvalPanic || r.Err.Panic != c.pc {
					t.Errorf("%s: got %+v, want panic %v", name, r.Err, c.pc)
				}
			case r.Err != nil:
				t.Errorf("%s: %+v", name, r.Err)
			default:
				want := c.want
				if !read {
					want = 1
				}
				if got := w.intOf(r.Value); got != want {
					t.Errorf("%s: %d, want %d", name, got, want)
				}
			}
		}
	}
}
