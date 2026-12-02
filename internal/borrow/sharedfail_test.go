// Why: Signature.SharedBeforeFail names the type parameters a generic body
// may change a cell through, and the walk that finds them and the set union
// that grows them decide E0411 at every instance.
// What: TestOpenCells and TestUnionU32.
// How: openCells over the kit's types, with a Plain-bounded parameter
// beside open ones; unionU32 over a table, with the aliasing it promises.

package borrow

import (
	"slices"
	"testing"

	"mk/internal/types"
)

// openCells names an open parameter held inline (through [N]T and ?T), not
// one behind a reference, not a Plain-bounded one, and not a plain type.
func TestOpenCells(t *testing.T) {
	t.Parallel()
	k := newKit(t)
	k.plainParams[1] = true
	w := walkerOf(k, nil)
	p0, p1, p2 := k.tab.Param(0), k.tab.Param(1), k.tab.Param(2)
	for _, c := range []struct {
		name string
		ty   types.TypeID
		want []uint32
	}{
		{"T", p0, []uint32{0}},
		{"U: Plain", p1, nil},
		{"[2]T", k.tab.Array(k.lenArg(2), p0), []uint32{0}},
		{"?V", k.tab.Optional(p2), []uint32{2}},
		{"?[2]V", k.tab.Optional(k.tab.Array(k.lenArg(2), p2)), []uint32{2}},
		{"&T", k.tab.Ref(p0), nil},
		{"mut T", k.tab.Mut(p0), nil},
		{"i32", types.I32, nil},
		{"Res", k.Res, nil},
	} {
		if got := w.openCells(c.ty); !slices.Equal(got, c.want) {
			t.Errorf("openCells(%s) = %v, want %v", c.name, got, c.want)
		}
	}
}

func TestUnionU32(t *testing.T) {
	t.Parallel()
	for _, c := range []struct{ a, b, want []uint32 }{
		{nil, nil, nil},
		{[]uint32{1}, nil, []uint32{1}},
		{nil, []uint32{2}, []uint32{2}},
		{[]uint32{0, 2}, []uint32{1, 2, 3}, []uint32{0, 1, 2, 3}},
		{[]uint32{0, 1, 2}, []uint32{1}, []uint32{0, 1, 2}},
		{[]uint32{5}, []uint32{0}, []uint32{0, 5}},
	} {
		if got := unionU32(c.a, c.b); !slices.Equal(got, c.want) {
			t.Errorf("unionU32(%v, %v) = %v, want %v", c.a, c.b, got, c.want)
		}
	}
	// b adds nothing: a itself comes back, so a shared list is never copied.
	a := []uint32{1, 4}
	if got := unionU32(a, []uint32{4}); &got[0] != &a[0] {
		t.Error("unionU32 copied a when b added nothing")
	}
}
