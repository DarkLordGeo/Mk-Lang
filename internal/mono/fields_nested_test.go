// Why: a generic fields loop may hold another generic fields loop, and the
// unroll must give every innermost copy its own fields at every depth.
// What: TestFieldsNested over hand-built bodies of nested generic fields
// loops, two and three deep, over one type parameter or one per depth, with
// heterogeneous fields and with depths that have no field.
// How: nestedFields builds the shape lower emits (per loop: header, body,
// latch, the inner loop's blocks, exit); the test walks each instance from
// its entry and compares the visits, in order, with the cartesian product
// of the fields, checking each visit's projections, names and local types.

package mono

import (
	"fmt"
	"slices"
	"strings"
	"testing"

	"mk/internal/mir"
	"mk/internal/source"
	"mk/internal/types"
)

// nestedFields declares a function with depth nested generic fields loops
// and returns it with the name locals n_0..n_{depth-1}. With same, every
// loop is over the one visible parameter x: T0; otherwise loop k is over
// parameter k. Loop k's hidden generic is visible+k; its body binds
// v_k = &x.(field of loop k) and n_k = the field's name, and the innermost
// body builds the record (f0: v_0, ..., f{depth-1}: v_{depth-1}).
func nestedFields(w *world, depth int, same bool) (types.ItemID, []mir.LocalID) {
	tab := w.tab
	visible := depth
	if same {
		visible = 1
	}
	var params []types.TypeID
	for k := 0; k < visible; k++ {
		params = append(params, tab.Param(uint32(k)))
	}
	w.pos++
	nest := w.fn(fmt.Sprintf("Nest%d", w.pos), visible, params, types.Void)
	gb := mir.NewBody(nest, w.span(), types.Void)
	gb.GenericCount = uint32(visible + depth)
	for k := range params {
		gb.AddParam(params[k], w.in.Intern(fmt.Sprintf("x%d", k)), 0)
	}
	over := func(k int) (mir.LocalID, types.TypeID) {
		if same {
			return 1, params[0]
		}
		return mir.LocalID(k + 1), params[k]
	}
	hidden := func(k int) types.TypeID { return tab.Param(uint32(visible + k)) }
	vs := make([]mir.LocalID, depth)
	ns := make([]mir.LocalID, depth)
	var rf []types.RecordField
	for k := 0; k < depth; k++ {
		vs[k] = gb.AddLocal(mir.Local{Type: tab.Ref(hidden(k)), Kind: mir.LocalUser, Loop: mir.NoLoop})
		ns[k] = gb.AddLocal(mir.Local{Type: types.Str, Kind: mir.LocalUser, Loop: mir.NoLoop})
		rf = append(rf, types.RecordField{Name: w.in.Intern(fmt.Sprintf("f%d", k)), Type: tab.Ref(hidden(k))})
	}
	rec := tab.Record(rf)
	visit := gb.AddLocal(mir.Local{Type: rec, Kind: mir.LocalUser, Loop: mir.NoLoop})
	entry := gb.AddBlock(mir.OriginBody, mir.NoDefer)
	// level allocates loop k's blocks in lower's order (header, body,
	// latch, the inner loop's blocks, exit) and returns its header; its
	// exit goes to after, or returns.
	var level func(k int, after mir.BlockID) mir.BlockID
	level = func(k int, after mir.BlockID) mir.BlockID {
		bb := blocks(gb, 3)
		h, body, latch := bb[0], bb[1], bb[2]
		id := len(gb.Loops)
		x, xt := over(k)
		gb.Loops = append(gb.Loops, mir.LoopInfo{Header: h, Holder: mir.NoLocal, FieldsOf: xt, FieldsParam: uint32(visible + k)})
		w.gotoTerm(gb, h, body)
		fp := gb.Place(x, mir.Projection{Kind: mir.ProjField, FieldLoop: true, A: uint32(id), Type: hidden(k)})
		w.stmt(gb, body, gb.Place(vs[k]), mir.Rvalue{Kind: mir.RvRef, Borrow: mir.Shared, Place: fp, Type: tab.Ref(hidden(k))})
		w.stmt(gb, body, gb.Place(ns[k]), mir.Rvalue{Kind: mir.RvFieldName, Field: mir.FieldRef{Loop: true, Index: uint32(id)}, Type: types.Str})
		if k+1 < depth {
			w.gotoTerm(gb, body, level(k+1, latch))
		} else {
			ops := make([]mir.Operand, depth)
			for j := range ops {
				ops[j] = copyOf(gb, vs[j])
			}
			w.stmt(gb, body, gb.Place(visit), mir.Rvalue{Kind: mir.RvAggregate, Agg: mir.AggRecord, Type: rec, Ops: gb.AddOperands(ops...)})
			w.gotoTerm(gb, body, latch)
		}
		exit := gb.AddBlock(mir.OriginBody, mir.NoDefer)
		gb.Loops[id].Exit = exit
		w.gotoTerm(gb, latch, exit)
		if after == mir.NoBlock {
			w.retTerm(gb, exit)
		} else {
			w.gotoTerm(gb, exit, after)
		}
		return h
	}
	w.gotoTerm(gb, entry, level(0, mir.NoBlock))
	w.bodies[nest] = gb
	return nest, ns
}

// fieldOf is one field of a test record: its name and type.
type fieldOf struct {
	name string
	typ  types.TypeID
}

// recordOf is the record of fs.
func (w *world) recordOf(fs []fieldOf) types.TypeID {
	var rf []types.RecordField
	for _, f := range fs {
		rf = append(rf, types.RecordField{Name: w.in.Intern(f.name), Type: f.typ})
	}
	return w.tab.Record(rf)
}

// byName is fs in a record's (name) order, the order a fields loop visits.
func byName(fs []fieldOf) []fieldOf {
	out := slices.Clone(fs)
	slices.SortFunc(out, func(a, b fieldOf) int { return strings.Compare(a.name, b.name) })
	return out
}

// visits walks ib from its entry along its gotos to its return and lists
// each innermost visit as "n0.n1...:t0,t1,..." (the name locals' values,
// then the types the visit's references point at). Each reference must be
// a fixed field step whose index is its name's position in levels and
// whose type its local's type refers to.
func visits(t *testing.T, w *world, ib *mir.Body, ns []mir.LocalID, levels [][]fieldOf) []string {
	t.Helper()
	tab := w.tab
	pr := func() string { return (&mir.Printer{Types: tab, Items: w.items}).Print(ib) }
	name := map[mir.LocalID]string{}
	field := map[mir.LocalID]uint32{}
	var out []string
	cur := mir.EntryBlock
	for steps := 0; ; steps++ {
		if steps > 10000 {
			t.Fatalf("no return reached:\n%s", pr())
		}
		blk := ib.Blocks[cur]
		for _, st := range blk.Stmts {
			rv := st.Rvalue
			switch rv.Kind {
			case mir.RvRef:
				pj := ib.Proj(rv.Place)
				if len(pj) != 1 || pj[0].Kind != mir.ProjField || pj[0].FieldLoop {
					t.Fatalf("bb%d: a reference to %v, want one fixed field step:\n%s", cur, pj, pr())
				}
				if got, want := ib.Locals[st.Place.Local].Type, tab.Ref(pj[0].Type); got != want {
					t.Fatalf("bb%d: local _%d is %s, its field %s:\n%s", cur, st.Place.Local, tab.TypeString(got, nil), tab.TypeString(want, nil), pr())
				}
				field[st.Place.Local] = pj[0].A
			case mir.RvFieldName:
				t.Fatalf("bb%d keeps a fields-loop name:\n%s", cur, pr())
			case mir.RvUse:
				if rv.A.Kind == mir.OpConst && rv.A.Type == types.Str {
					name[st.Place.Local] = strings.Trim(tab.ConstString(rv.A.Const), `"`)
				}
			case mir.RvAggregate:
				rt := tab.Get(ib.Locals[st.Place.Local].Type)
				if rt.Kind != types.KRecord || len(rt.Fields) != len(ns) {
					t.Fatalf("bb%d: visit local _%d is %s:\n%s", cur, st.Place.Local, tab.TypeString(ib.Locals[st.Place.Local].Type, nil), pr())
				}
				var names, ts []string
				for j, o := range ib.Operands[rv.Ops.Start:rv.Ops.End()] {
					ot := ib.OperandType(o)
					if ot != rt.Fields[j].Type {
						t.Fatalf("bb%d: visit field f%d is %s, its operand %s:\n%s", cur, j, tab.TypeString(rt.Fields[j].Type, nil), tab.TypeString(ot, nil), pr())
					}
					n := name[ns[j]]
					fi, ok := field[o.Place.Local]
					if !ok || int(fi) >= len(levels[j]) || levels[j][fi].name != n {
						t.Fatalf("bb%d: visit field f%d is field %d (set %v) under name %q:\n%s", cur, j, fi, ok, n, pr())
					}
					names, ts = append(names, n), append(ts, tab.TypeString(tab.Get(ot).Elem, nil))
				}
				out = append(out, strings.Join(names, ".")+":"+strings.Join(ts, ","))
			}
		}
		switch blk.Term.Kind {
		case mir.TermGoto:
			cur = blk.Term.Target
		case mir.TermReturn:
			return out
		default:
			t.Fatalf("bb%d ends with %v:\n%s", cur, blk.Term.Kind, pr())
		}
	}
}

// product lists the expected visits of nested loops over levels, in order,
// in visits' form.
func product(tab *types.Table, levels [][]fieldOf) []string {
	type partial struct{ names, ts []string }
	cur := []partial{{}}
	for _, fs := range levels {
		var next []partial
		for _, p := range cur {
			for _, f := range fs {
				next = append(next, partial{append(slices.Clone(p.names), f.name), append(slices.Clone(p.ts), tab.TypeString(f.typ, nil))})
			}
		}
		cur = next
	}
	var out []string
	for _, p := range cur {
		out = append(out, strings.Join(p.names, ".")+":"+strings.Join(p.ts, ","))
	}
	return out
}

// TestFieldsNested: nested generic fields loops unroll to one innermost copy
// per combination of fields, visited in order, each with its own names,
// field projections and locals of its own fields' types (fields of
// different types at every depth); no loop keeps FieldsOf, no local keeps a
// hidden generic, the instance validates and the generic body is unchanged.
// A depth with no field leaves no visit and no open type.
func TestFieldsNested(t *testing.T) {
	w := newWorld()
	tab := w.tab
	abc := []fieldOf{{"a", types.Int}, {"b", types.Bool}, {"c", types.Str}}
	vu := []fieldOf{{"v", tab.Optional(types.Int)}, {"u", types.U8}}
	one := []fieldOf{{"k", types.I32}}
	var none []fieldOf
	for _, tc := range []struct {
		name   string
		depth  int
		same   bool
		levels [][]fieldOf
	}{
		{"one type twice", 2, true, [][]fieldOf{abc, abc}},
		{"one type with one field", 2, true, [][]fieldOf{one, one}},
		{"one type without fields", 2, true, [][]fieldOf{none, none}},
		{"one type three deep", 3, true, [][]fieldOf{vu, vu, vu}},
		{"two types", 2, false, [][]fieldOf{abc, vu}},
		{"two types swapped", 2, false, [][]fieldOf{vu, abc}},
		{"outer without fields", 2, false, [][]fieldOf{none, abc}},
		{"inner without fields", 2, false, [][]fieldOf{abc, none}},
		{"neither with fields", 2, false, [][]fieldOf{none, none}},
		{"three types", 3, false, [][]fieldOf{vu, abc, one}},
		{"three deep, middle without fields", 3, false, [][]fieldOf{vu, none, abc}},
		{"three deep, innermost without fields", 3, false, [][]fieldOf{abc, vu, none}},
		{"three deep, outermost without fields", 3, false, [][]fieldOf{none, vu, abc}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			nest, ns := nestedFields(w, tc.depth, tc.same)
			gb := w.bodies[nest]
			nloops, nblocks := len(gb.Loops), len(gb.Blocks)
			n := tc.depth
			if tc.same {
				n = 1
			}
			var args []types.GenericArg
			for k := 0; k < n; k++ {
				args = append(args, ty(w.recordOf(tc.levels[k])))
			}
			var ib *mir.Body
			if ie := source.Guard("t", source.Span{}, func() { ib = Instantiate(w, nest, args, Options{Validate: true}) }); ie != nil {
				t.Fatalf("instance: %s", ie)
			}
			pr := (&mir.Printer{Types: tab, Items: w.items}).Print(ib)
			var levels [][]fieldOf
			for _, l := range tc.levels {
				levels = append(levels, byName(l))
			}
			got, want := visits(t, w, ib, ns, levels), product(tab, levels)
			if strings.Join(got, " ") != strings.Join(want, " ") {
				t.Fatalf("visits\n %q\nwant\n %q\n%s", got, want, pr)
			}
			for i, lp := range ib.Loops {
				if lp.FieldsOf != types.NoType {
					t.Fatalf("loop %d keeps FieldsOf %s:\n%s", i, tab.TypeString(lp.FieldsOf, nil), pr)
				}
			}
			for i, l := range ib.Locals {
				if !closed(tab, l.Type) {
					t.Fatalf("local _%d keeps %s:\n%s", i, tab.TypeString(l.Type, nil), pr)
				}
			}
			if len(gb.Loops) != nloops || len(gb.Blocks) != nblocks || gb.Loops[0].FieldsOf == types.NoType {
				t.Fatal("the generic body was modified")
			}
		})
	}
}
