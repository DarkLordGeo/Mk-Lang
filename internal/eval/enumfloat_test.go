// Why: compile-time evaluation must give the values code that runs gives:
// Cast[E](x) from a float to a payload-free enum panics at the cast for a
// value that is no discriminant of E, f32 negation gives an f32 bit pattern
// whatever its input word holds above the low 32 bits, and raw.FromAddr of
// equal addresses gives pointers raw.Same calls equal.
// What: TestCastFloatToEnum, checked casts from f64 and f32 to enums with
// signed, unsigned and sparse tags, their results read and unread;
// TestNegF32Width, unary Neg on f32 words with high bits set;
// TestFromAddrSame, raw.Same of FromAddr pointers, moved with raw.Offset.
// How: hand-built MIR bodies run through w.call, as in enumtag_test.go;
// results and panic codes are compared with the values native code gives
// (truncation toward zero, then the discriminant test, PanicCast at the cast;
// address equality for pointers). An Offset the evaluator cannot place in
// the address's 4 GiB window is refused, never answered.

package eval

import (
	"fmt"
	"math"
	"testing"

	"mk/internal/mir"
	"mk/internal/types"
)

func TestCastFloatToEnum(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	s8 := w.taggedEnum("FS8", types.I8, 0, 0xff, 0x80)
	sparse := w.taggedEnum("FSparse", types.U16, 3, 40000)
	color := w.taggedEnum("FColor", types.U8, 0, 4)
	f64 := func(x float64) uint64 { return math.Float64bits(x) }
	f32 := func(x float32) uint64 { return uint64(math.Float32bits(x)) }
	for _, c := range []struct {
		name string
		to   types.TypeID
		from types.TypeID
		n    uint64 // the source bits
		pc   types.PanicCode
		want int64 // i64(the result) when pc is none
	}{
		{"f64 4 to Color", color, types.F64, f64(4), 0, 4},
		{"f64 4.9 to Color", color, types.F64, f64(4.9), 0, 4},
		{"f64 0 to Color", color, types.F64, f64(0), 0, 0},
		{"f64 -0.5 to Color", color, types.F64, f64(-0.5), 0, 0},
		{"f64 2 to Color: no discriminant", color, types.F64, f64(2), types.PanicCast, 0},
		{"f64 255 to Color: no discriminant", color, types.F64, f64(255), types.PanicCast, 0},
		{"f64 256 to Color: outside u8", color, types.F64, f64(256), types.PanicCast, 0},
		{"f64 NaN to Color", color, types.F64, f64(math.NaN()), types.PanicCast, 0},
		{"f32 4 to Color", color, types.F32, f32(4), 0, 4},
		{"f32 2 to Color: no discriminant", color, types.F32, f32(2), types.PanicCast, 0},
		{"f32 1.5 to Color: no discriminant", color, types.F32, f32(1.5), types.PanicCast, 0},
		{"f64 -1 to S8", s8, types.F64, f64(-1), 0, -1},
		{"f64 -128 to S8", s8, types.F64, f64(-128), 0, -128},
		{"f64 -1.5 to S8", s8, types.F64, f64(-1.5), 0, -1},
		{"f64 -2 to S8: no discriminant", s8, types.F64, f64(-2), types.PanicCast, 0},
		{"f64 1 to S8: no discriminant", s8, types.F64, f64(1), types.PanicCast, 0},
		{"f32 -1 to S8", s8, types.F32, f32(-1), 0, -1},
		{"f32 -3 to S8: no discriminant", s8, types.F32, f32(-3), types.PanicCast, 0},
		{"f64 40000 to Sparse", sparse, types.F64, f64(40000), 0, 40000},
		{"f32 3 to Sparse", sparse, types.F32, f32(3), 0, 3},
		{"f64 4 to Sparse: no discriminant", sparse, types.F64, f64(4), types.PanicCast, 0},
		{"f32 0 to Sparse: no discriminant", sparse, types.F32, f32(0), types.PanicCast, 0},
	} {
		for _, read := range []bool{true, false} {
			name := fmt.Sprintf("%s, read %v", c.name, read)
			f := w.fn("lib", "FC "+name, types.I64)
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

func TestNegF32Width(t *testing.T) {
	t.Parallel()
	ti := &tinfo{class: cFloat, width: 4, ty: &types.Type{}}
	for _, c := range []struct{ a, want uint64 }{
		{0xdead0000_3f800000, 0xbf800000},
		{0xffffffff_bf800000, 0x3f800000},
		{0x00000001_00000000, 0x80000000},
		{0x80000000_7fc00001, 0xffc00001},
		{0x3f800000, 0xbf800000},
	} {
		if got, pc := unary(mir.Neg, ti, c.a); got != c.want || pc != types.PanicNone {
			t.Errorf("f32 -(%#x) = %#x, %v; want %#x", c.a, got, pc, c.want)
		}
	}
}

func TestFromAddrSame(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	pu8 := w.tab.RawPtr(types.U8)
	fromAddr := w.raw("FromAddr", pu8, types.Uint)
	offset := w.raw("Offset", pu8, pu8, types.Int)
	same := w.raw("Same", types.Bool, pu8, pu8)
	const refused = -1
	for _, c := range []struct {
		name string
		a    uint64
		off  int64 // raw.Offset applied to FromAddr(a), 0 for none
		b    uint64
		want int64 // 1 same, 0 not, refused for a refusal
	}{
		{"equal", 4096, 0, 4096, 1},
		{"apart", 4096, 0, 8192, 0},
		{"moved", 4096, 4, 4100, 1},
		{"moved back", 4100, -4, 4096, 1},
		{"moved apart", 4096, 4, 4096, 0},
		{"high", 0x1_0000_1000, 0, 0x1_0000_1000, 1},
		{"high apart", 0x1_0000_1000, 0, 0x2_0000_1000, 0},
		{"low and high", 0x1000, 0, 0x1_0000_1000, 0},
		{"window start", 0x1_0000_0000, 0, 0x1_0000_0000, 1},
		{"window start not null", 0x1_0000_0000, 0, 0, 0},
		{"null", 0, 0, 0, 1},
		{"max", math.MaxUint64, 0, math.MaxUint64, 1},
		{"across the window", 0xffff_fffc, 8, 0x1_0000_0004, refused},
		{"below the window", 4, -8, 0, refused},
	} {
		f := w.fn("lib", "FA "+c.name, types.Int)
		x := &seq{bb: w.body(f, types.Int)}
		pa, pm, pb, s := x.local(pu8), x.local(pu8), x.local(pu8), x.local(types.Bool)
		u8 := []types.TypeID{types.U8}
		x.call(fromAddr, u8, lp(pa), mir.Imm(types.Uint, c.a))
		if c.off != 0 {
			x.call(offset, u8, lp(pm), cp(pa), imm(types.Int, c.off))
			pa = pm
		}
		x.call(fromAddr, u8, lp(pb), mir.Imm(types.Uint, c.b))
		x.call(same, u8, lp(s), cp(pa), cp(pb))
		x.assign(x.cur, lp(0), mir.Rvalue{Kind: mir.RvCast, Cast: mir.CastLossless, A: cp(s), Type: types.Int})
		x.ret(x.cur)
		x.done()
		// Two evaluations by one evaluator: each has its own pointers and
		// gives the same answer.
		e := w.evaluator(0)
		for run := 0; run < 2; run++ {
			r := w.call(e, f, 0)
			switch {
			case c.want == refused:
				if r.Err == nil || r.Err.Kind != types.EvalRefused || r.Err.Refusal != types.RefuseRawAccess {
					t.Errorf("%s (run %d): got %+v, want refused raw access", c.name, run, r.Err)
				}
			case r.Err != nil:
				t.Errorf("%s (run %d): %+v", c.name, run, r.Err)
			default:
				if got := w.intOf(r.Value); got != c.want {
					t.Errorf("%s (run %d): Same %d, want %d", c.name, run, got, c.want)
				}
			}
		}
	}
}
