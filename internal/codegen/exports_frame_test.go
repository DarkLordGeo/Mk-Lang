// Why: an export thunk entered from a foreign thread copies its lowered
// arguments and result through a frame on its stack; an AArch64
// homogeneous float aggregate of three or four doubles travels as one
// [3 x double] or [4 x double] value, wider than two eightbytes.
// What: TestThunkFrameLayout (llTypeSize and frameLayout over a table of
// LLVM types) and TestExportThunkFrame: on every target and profile, for
// exports taking and returning float aggregates of every width up to four
// doubles and integer aggregates of two and five words, each frame cell
// the thunk stores and @sym.fromc loads holds its whole value, no two cells
// overlap, and every cell lies inside the frame's alloca.
// How: hand-built bodies; the thunk's frame alloca, its GEPs
// and the stores and loads through them are read from the IR, and each
// value's size is its LLVM type's.

package codegen

import (
	"regexp"
	"strconv"
	"strings"
	"testing"

	"mk/internal/llvm"
	"mk/internal/mir"
	"mk/internal/types"
)

// frameExport is one export extern of thunkFrameBodies: its parameters and
// result.
type frameExport struct {
	name   string
	params []types.TypeID
	result types.TypeID
}

// thunkFrameBodies: std.task's FromCNeeded and RunFromC, the float
// aggregates F2 {f32 x2}, F4 {f32 x4}, D2 {f64 x2}, D3 {f64 x3} and
// D4 {f64 x4}, the integer aggregates P2 {int x2} and I5 {int x5}, and
// one export extern with a body per frameExport, each
// returning its first parameter of the result type, 7 for an int.
func thunkFrameBodies(e *testEnv) ([]*mir.Body, []types.ItemID, []frameExport) {
	u8p := e.tt.RawPtr(types.U8)
	entryT := e.tt.Fn(types.FnType{Params: []types.FnParam{{Type: u8p}}, Result: types.Void})
	bodiless := []types.ItemID{e.fnIn("std.task", "", "FromCNeeded", nil, types.Bool, false),
		e.fnIn("std.task", "", "RunFromC", []types.TypeID{entryT, u8p}, types.Void, false)}
	f2 := e.structT("F2", types.F32, types.F32)
	f4 := e.structT("F4", types.F32, types.F32, types.F32, types.F32)
	d2 := e.structT("D2", types.F64, types.F64)
	d3 := e.structT("D3", types.F64, types.F64, types.F64)
	d4 := e.structT("D4", types.F64, types.F64, types.F64, types.F64)
	p2 := e.structT("P2", types.Int, types.Int)
	i5 := e.structT("I5", types.Int, types.Int, types.Int, types.Int, types.Int)
	exps := []frameExport{
		{"Ret4", []types.TypeID{d4}, d4},
		{"Ret3", []types.TypeID{d3}, d3},
		{"Mix", []types.TypeID{d3, d4, types.Int, f4, d4, d2, f2}, d4},
		{"Args", []types.TypeID{d4, d4, d3, d3}, types.Int},
		{"Void4", []types.TypeID{d4, types.Int, d4}, types.Void},
		{"Small", []types.TypeID{d2, f4, types.Int}, d2},
		{"Ints", []types.TypeID{p2, i5, types.Int, d4, p2}, p2},
		{"Wide", []types.TypeID{i5, d3}, i5},
	}
	var bodies []*mir.Body
	for _, x := range exps {
		id := e.fn(x.name, x.params, x.result, 0)
		it := e.items.Get(id)
		it.Exported = true
		it.Decl.(*types.FuncDecl).Sig.Extern = true
		f := e.body(id)
		sp := f.at(2, 3)
		switch {
		case x.result == types.Void:
		case x.result == types.Int:
			f.assign(place(0), use(mir.Imm(types.Int, 7)), sp)
		default:
			for i, p := range x.params {
				if p == x.result {
					f.assign(place(0), use(mir.Copy(place(mir.LocalID(i+1)))), sp)
					break
				}
			}
		}
		f.ret(sp)
		bodies = append(bodies, f.b)
	}
	return bodies, bodiless, exps
}

var (
	frameAlloca = regexp.MustCompile(`(%[\w.]+) = alloca \[(\d+) x i8\]`)
	frameGEP    = regexp.MustCompile(`(%[\w.]+) = getelementptr (?:inbounds )?i8, ptr (%[\w.]+), i64 (\d+)`)
	thunkParam  = regexp.MustCompile(`%p\d+\b`)
	frameStore  = regexp.MustCompile(`store (.+?) %[\w.]+, ptr (%[\w.]+), align`)
	frameLoad   = regexp.MustCompile(`= load (.+?), ptr (%[\w.]+), align`)
)

// llTypeBytes is the size of an LLVM type spelled as the thunks spell their
// lowered values: iN, float, double, ptr, [n x T], <n x T> and literal
// structs of naturally aligned fields.
func llTypeBytes(t *testing.T, ty string) (size, align uint64) {
	t.Helper()
	ty = strings.TrimSpace(ty)
	switch {
	case ty == "float":
		return 4, 4
	case ty == "double", ty == "ptr":
		return 8, 8
	case strings.HasPrefix(ty, "i"):
		bits, err := strconv.Atoi(ty[1:])
		if err != nil {
			t.Fatalf("type %q", ty)
		}
		n := uint64(1)
		for n*8 < uint64(bits) {
			n *= 2
		}
		return n, min(n, 16)
	case strings.HasPrefix(ty, "["), strings.HasPrefix(ty, "<"):
		inner := ty[1 : len(ty)-1]
		i := strings.Index(inner, " x ")
		n, err := strconv.ParseUint(strings.TrimSpace(inner[:i]), 10, 64)
		if err != nil {
			t.Fatalf("type %q", ty)
		}
		es, ea := llTypeBytes(t, inner[i+3:])
		return n * es, ea
	case strings.HasPrefix(ty, "{"):
		var off, al uint64 = 0, 1
		for _, f := range strings.Split(strings.Trim(ty, "{} "), ",") {
			fs, fa := llTypeBytes(t, f)
			off = (off + fa - 1) / fa * fa
			off += fs
			al = max(al, fa)
		}
		return (off + al - 1) / al * al, al
	}
	t.Fatalf("no size for LLVM type %q", ty)
	return 0, 0
}

// frameCells checks fn's frame accesses: every store or load through a
// GEP of the frame (the frame alloca's register, or fromc's parameter
// %p0) covers bytes inside the frame (size frameSize; 0 for fromc, whose
// bound is the thunk's) and no two cells overlap; it returns the cells.
func frameCells(t *testing.T, fnName, txt, frame string, frameSize uint64) map[uint64]uint64 {
	t.Helper()
	geps := map[string]uint64{}
	for _, m := range frameGEP.FindAllStringSubmatch(txt, -1) {
		if m[2] == frame {
			off, _ := strconv.ParseUint(m[3], 10, 64)
			geps[m[1]] = off
		}
	}
	cells := map[uint64]uint64{} // offset -> bytes
	note := func(ty, p string) {
		off, ok := geps[p]
		if !ok {
			return
		}
		size, _ := llTypeBytes(t, ty)
		cells[off] = max(cells[off], size)
	}
	for _, m := range frameStore.FindAllStringSubmatch(txt, -1) {
		note(m[1], m[2])
	}
	for _, m := range frameLoad.FindAllStringSubmatch(txt, -1) {
		note(m[1], m[2])
	}
	for off, size := range cells {
		if frameSize > 0 && off+size > frameSize {
			t.Errorf("%s: the cell at %d holds %d bytes, past the %d-byte frame:\n%s", fnName, off, size, frameSize, txt)
		}
		for o2 := range cells {
			if o2 > off && o2 < off+size {
				t.Errorf("%s: the cell at %d holds %d bytes and overlaps the cell at %d:\n%s", fnName, off, size, o2, txt)
			}
		}
	}
	return cells
}

func TestExportThunkFrame(t *testing.T) {
	t.Parallel()
	for _, target := range types.Targets() {
		for _, prof := range []types.Profile{types.Dev, types.Release} {
			testThunkFrame(t, target, prof)
		}
	}
}

func testThunkFrame(t *testing.T, target types.Target, prof types.Profile) {
	t.Run(target.Name+"/"+prof.String(), func(t *testing.T) {
		e := newTestEnv()
		bodies, bodiless, exps := thunkFrameBodies(e)
		ll := emit(t, e, unitOf(e, bodies, bodiless...), target, prof)
		var widest uint64
		for _, x := range exps {
			sym := "mk.main." + x.name
			th := fnText(ll, sym)
			if !strings.Contains(th, "@mk.std.task.RunFromC(") {
				t.Fatalf("%s has no thunk:\n%s", sym, th)
			}
			am := frameAlloca.FindStringSubmatch(th)
			if am == nil {
				t.Fatalf("%s: no frame alloca:\n%s", sym, th)
			}
			size, _ := strconv.ParseUint(am[2], 10, 64)
			cells := frameCells(t, sym, th, am[1], size)
			head := th[:strings.Index(th, "\n")]
			want := map[string]bool{}
			for _, p := range thunkParam.FindAllString(head, -1) {
				want[p] = true
			}
			n := len(want)
			if !strings.Contains(head, " void @"+sym+"(") {
				n++
			}
			if len(cells) != n {
				t.Errorf("%s: the thunk fills %d frame cells, want %d (each lowered parameter and the result):\n%s", sym, len(cells), n, th)
			}
			for _, c := range cells {
				widest = max(widest, c)
			}
			fc := fnText(ll, sym+".fromc")
			fcells := frameCells(t, sym+".fromc", fc, "%p0", 0)
			if len(fcells) != len(cells) {
				t.Errorf("%s.fromc touches %d frame cells, the thunk %d:\n%s", sym, len(fcells), len(cells), fc)
			}
			for off, n := range fcells {
				if cells[off] != n {
					t.Errorf("%s.fromc reads or writes %d bytes at %d, the thunk %d", sym, n, off, cells[off])
				}
			}
		}
		// AArch64 passes and returns D4 as one [4 x double].
		if target.Arch == types.ArchArm64 && widest != 32 {
			t.Errorf("the widest frame cell is %d bytes, want 32 ([4 x double])", widest)
		}
		clangC(t, target, t.TempDir(), "pack", ll, "-O2")
	})
}

func TestThunkFrameLayout(t *testing.T) {
	t.Parallel()
	m := llvm.NewModule("t", "", "")
	f, d := m.Float(), m.Double()
	for _, c := range []struct {
		ty   llvm.Type
		want uint64
	}{
		{m.I(1), 1}, {m.I(8), 1}, {m.I(16), 2}, {m.I(24), 4}, {m.I(32), 4}, {m.I(64), 8}, {m.I(128), 16},
		{f, 4}, {d, 8}, {m.Ptr(), 8},
		{m.Array(2, f), 8}, {m.Array(4, f), 16}, {m.Array(2, d), 16}, {m.Array(3, d), 24}, {m.Array(4, d), 32},
		{m.Array(2, m.I(64)), 16}, {m.Vector(2, f), 8}, {m.Vector(3, f), 16},
		{m.Struct(false, d, d), 16}, {m.Struct(false, m.I(8), m.I(64)), 16}, {m.Struct(true, m.I(8), m.I(64)), 9},
		{m.Struct(false, m.I(64), m.I(8)), 16}, {m.Struct(false), 0},
		{m.Struct(false, m.Array(3, d), m.I(32)), 32},
	} {
		if got := llTypeSize(c.ty); got != c.want {
			t.Errorf("llTypeSize(%s) = %d, want %d", c.ty, got, c.want)
		}
	}
	for _, c := range []struct {
		ts   []llvm.Type
		offs []uint64
		size uint64
	}{
		{nil, []uint64{}, 16},
		{[]llvm.Type{m.I(64)}, []uint64{0}, 16},
		{[]llvm.Type{m.Ptr(), m.Ptr(), m.I(64)}, []uint64{0, 16, 32}, 48},
		{[]llvm.Type{m.Array(4, d)}, []uint64{0}, 32},
		{[]llvm.Type{m.Array(3, d), m.Array(4, d), m.I(64), m.Array(4, f), m.Array(4, d)}, []uint64{0, 32, 64, 80, 96}, 128},
		{[]llvm.Type{m.Struct(false, d, d), m.I(128), m.Array(3, d)}, []uint64{0, 16, 32}, 64},
	} {
		offs, size := frameLayout(c.ts)
		if size != c.size || len(offs) != len(c.offs) {
			t.Errorf("frameLayout(%v) = %v, %d; want %v, %d", c.ts, offs, size, c.offs, c.size)
			continue
		}
		for i := range offs {
			if offs[i] != c.offs[i] {
				t.Errorf("frameLayout(%v) = %v, %d; want %v, %d", c.ts, offs, size, c.offs, c.size)
				break
			}
		}
	}
}
