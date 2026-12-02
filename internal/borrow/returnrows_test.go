// Why: a caller reads an inferred summary's field rows in place of its whole
// row, so every field row must cover every return exit, a whole one too, in
// either order, while a function whose exits are all split or all whole keeps
// the rows it had.
//
// What: TestReturnRowsCoverWholeExits, a table over the order and kind of two
// return exits of Pick(x: &i32, y: &i32, s: &P, c: bool): P.
//
// How: builds Pick's MIR with kit, one exit per arm (a literal P(a: x, b: y)
// is split, `*s` is whole), infers its summary, and compares each row with
// the origins the exits put in it.

package borrow

import (
	"testing"

	"mk/internal/mir"
	"mk/internal/types"
)

func TestReturnRowsCoverWholeExits(t *testing.T) {
	t.Parallel()
	const split, whole = "split", "whole"
	for _, tc := range []struct {
		name string
		arms [2]string
	}{
		{"split-then-whole", [2]string{split, whole}},
		{"whole-then-split", [2]string{whole, split}},
		{"split-only", [2]string{split, split}},
		{"whole-only", [2]string{whole, whole}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			k := newKit(t)
			ri := refI32(k)
			k.structItem(k.main, "P", 0, false, false, field("a", ri), field("b", ri))
			pT := k.named("P")
			rp := k.tab.Ref(pT)
			s := k.fn("Pick", []types.Param{k.param("x", ri), k.param("y", ri), k.param("s", rp), k.param("c", types.Bool)}, pT, types.EmptyErrors)
			m := k.body(s)
			arm := [2]mir.BlockID{m.block(), m.block()}
			m.branch(cp(m.local(4)), arm[0], arm[1])
			for i, kind := range tc.arms {
				m.at(arm[i])
				if kind == split {
					m.set(0, m.agg(mir.AggStruct, k.item("P"), pT, cp(m.local(1)), cp(m.local(2))))
				} else {
					m.set(0, use(cp(m.pl(3, deref(pT)))))
				}
				m.ret(mir.ExitNormal)
			}
			env := k.env(s)
			env.InferBoundary = true
			res := Check(m.b, env)
			if len(res.Diags) != 0 {
				t.Fatalf("unexpected diags: %v", res.Diags)
			}
			bs := res.Boundary
			if bs == nil {
				t.Fatal("no summary")
			}
			var wholeRow types.OriginPair
			fieldRows := map[uint32]types.OriginPair{}
			for _, r := range bs.Returns {
				if r.Whole {
					wholeRow = r.OriginPair
				} else {
					fieldRows[r.Field] = r.OriginPair
				}
			}
			// What `*s` holds: every origin of the whole row that is
			// neither x's nor y's own loan.
			var behindS types.OriginPair
			hx, hy := bs.HeldOrigin(1), bs.HeldOrigin(2)
			wholeRow.Shared.ForEach(func(id uint32) {
				if id != hx && id != hy {
					behindS.Shared.Set(id)
				}
			})
			wholeRow.Exclusive.ForEach(func(id uint32) {
				if id != hx && id != hy {
					behindS.Exclusive.Set(id)
				}
			})
			hasSplit := tc.arms[0] == split || tc.arms[1] == split
			hasWhole := tc.arms[0] == whole || tc.arms[1] == whole
			if hasWhole && behindS.IsEmpty() {
				t.Fatalf("whole row %+v holds nothing behind s", wholeRow)
			}
			if !hasSplit {
				if len(fieldRows) != 0 {
					t.Fatalf("all exits whole: field rows %+v, want none", fieldRows)
				}
				return
			}
			for f, own := range []uint32{hx, hy} {
				row, ok := fieldRows[uint32(f)]
				if !ok {
					t.Fatalf("no row for field %d: %+v", f, bs.Returns)
				}
				var want types.OriginPair
				want.Shared.Set(own)
				if hasWhole {
					want.Union(behindS)
				}
				if !row.Equal(want) {
					t.Errorf("field %d row = %+v, want %+v (whole row %+v)", f, row, want, wholeRow)
				}
			}
		})
	}
}
