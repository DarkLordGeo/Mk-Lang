// Why: StConsume names its value by Place (a local and its projections), not
// by Local. The leaf inliner must carry that place over to the inlined
// locals and projections, and the cleanup must count it as a read of its
// local and of every index local in it; else an inlined consume names a
// caller local or a projection range of the wrong body, and a cleaned body
// consumes a temporary whose value (or index) was deleted.
//
// What: TestInlineConsumePlace (a projected, nested, whole-local and
// repeated consume inlined from a single-block instance leaf, then
// cleaned), TestInlineConsumeIndexed (a consume of xs[i]),
// TestCleanConsumeKeepsSource, TestCleanConsumeKeepsIndex and
// TestCleanConsumeIsAMention (the scope-end sweep).
// tests/programs/consumeinline runs the same shapes through mono and a
// release build.
//
// How: the leaves are lowered non-generic bodies, as mono leaves an
// instance; the caller's calls carry one type argument, as a call of an
// instance does, so InlineLeaves takes its instance-leaf path. Each result
// validates, every consume names the inlined local with the leaf's
// projection path, CleanMIR keeps what a consume reads, and eval gives the
// same value inlined and not.

package lower

import (
	"fmt"
	"strings"
	"testing"

	"mk/internal/mir"
	"mk/internal/source"
	"mk/internal/types"
)

// consumeDecls are the linear structs the consume programs take apart.
const consumeDecls = `linear struct E {}
linear struct S {
	e: E
	n: int
}
linear struct O {
	s: S
	k: int
}
Take(s: S): int {
	S(e: E(), n) := s
	return n
}
Whole(e: E, x: int): int {
	E() := e
	return x
}
Deep(o: O): int {
	O(s: S(e: E(), n), k) := o
	return n + k
}
`

// validateSafe is b.Validate, a panic inside it (a projection range out of
// the body's table) reported as an error.
func validateSafe(b *mir.Body, env *mir.Env) (err error) {
	defer func() {
		if r := recover(); r != nil {
			err = fmt.Errorf("validate panicked: %v", r)
		}
	}()
	return b.Validate(env)
}

// asInstanceCalls is a copy of b whose direct calls of the items named in
// leaves carry the type argument int, as mono leaves a call of an instance.
func asInstanceCalls(b *mir.Body, leaves map[types.ItemID]bool) *mir.Body {
	c := cloneForInline(b)
	for bi := range c.Blocks {
		t := &c.Blocks[bi].Term
		if t.Kind == mir.TermCall && t.Callee.Kind == mir.CallDirect && leaves[t.Callee.Fn.Item] {
			t.Callee.Fn.Args = c.AddGenericArgs(types.TypeArg(types.Int))
		}
	}
	return c
}

// consumeLines are the places b consumes, printed, in statement order.
func consumeLines(p *mir.Printer, b *mir.Body) []string {
	var out []string
	for _, ln := range strings.Split(p.Print(b), "\n") {
		if s := strings.TrimSpace(ln); strings.HasPrefix(s, "consume ") {
			out = append(out, s)
		}
	}
	return out
}

// assignedLocals reports the locals some statement or call assigns as a
// whole, the parameters among them.
func assignedLocals(b *mir.Body) []bool {
	set := make([]bool, len(b.Locals))
	for i := 1; i <= int(b.ParamCount); i++ {
		set[i] = true
	}
	for _, blk := range b.Blocks {
		for _, s := range blk.Stmts {
			if s.Kind == mir.StAssign && s.Place.Proj.Len == 0 {
				set[s.Place.Local] = true
			}
		}
		if blk.Term.Kind == mir.TermCall && blk.Term.Dest.Proj.Len == 0 {
			set[blk.Term.Dest.Local] = true
		}
	}
	return set
}

// wantConsumesDefined fails unless every consume of b names a local that b
// assigns, and every index local in its place too.
func wantConsumesDefined(t *testing.T, p *mir.Printer, b *mir.Body) {
	t.Helper()
	set := assignedLocals(b)
	for _, blk := range b.Blocks {
		for _, s := range blk.Stmts {
			if s.Kind != mir.StConsume {
				continue
			}
			if !set[s.Place.Local] {
				t.Errorf("consume %s names _%d, which nothing assigns:\n%s", p.PlaceString(b, s.Place), s.Place.Local, p.Print(b))
			}
			for _, pr := range b.Projections[s.Place.Proj.Start:s.Place.Proj.End()] {
				if pr.Kind == mir.ProjIndex && !set[pr.A] {
					t.Errorf("consume %s indexes by _%d, which nothing assigns:\n%s", p.PlaceString(b, s.Place), pr.A, p.Print(b))
				}
			}
		}
	}
}

func TestInlineConsumePlace(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name, h string
		// want are the consumes of the inlined H: the leaf's local (in the
		// leaf's numbering, offset by the locals before its splice) and
		// projection path, in order.
		inlined int
		want    []string
	}{
		{"field", "H(): int {\n\treturn Take(S(e: E(), n: 5))\n}\n", 1, []string{"consume _{0+2}.0"}},
		{"whole", "H(): int {\n\treturn Whole(E(), 7)\n}\n", 1, []string{"consume _{0+3}"}},
		{"nested", "H(): int {\n\treturn Deep(O(s: S(e: E(), n: 3), k: 4))\n}\n", 1, []string{"consume _{0+2}.0.0"}},
		// The caller's own projections come first, so a consume left with the
		// leaf's projection range would name one of them.
		{"after-caller-projections", "H(): int {\n\tS(e: E(), n) := S(e: E(), n: 9)\n\tO(s: S(e: E(), n: m), k) := O(s: S(e: E(), n: 1), k: 2)\n\treturn n + m + k + Deep(O(s: S(e: E(), n: 3), k: 4))\n}\n", 1, []string{"consume _", "consume _", "consume _{0+2}.0.0"}},
		{"three", "H(): int {\n\treturn Take(S(e: E(), n: 5)) + Whole(E(), 2) + Deep(O(s: S(e: E(), n: 3), k: 4))\n}\n", 3, []string{"consume _{0+2}.0", "consume _{1+3}", "consume _{2+2}.0.0"}},
		{"twice", "H(): int {\n\treturn Take(S(e: E(), n: 5)) - Take(S(e: E(), n: 1))\n}\n", 2, []string{"consume _{0+2}.0", "consume _{1+2}.0"}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			l := pcLower(t, consumeDecls+c.h, pcOpt{fold: true})
			cfg := l.w.lowerCfg()
			p := &mir.Printer{Types: l.w.tab, Items: l.w.items}
			env := &mir.Env{Types: cfg.Types, Callee: cfg.callee, Known: cfg.Known}
			leaves := map[types.ItemID]*mir.Body{}
			isLeaf := map[types.ItemID]bool{}
			for _, k := range []string{"Take", "Whole", "Deep"} {
				b := l.body(k)
				leaves[b.Item], isLeaf[b.Item] = b, true
			}
			orig := l.body("H")
			want := pcRun(l)
			hb := asInstanceCalls(orig, isLeaf)
			before := p.Print(hb)
			// Each splice adds the leaf's locals after those before it.
			var bases []int
			next := len(hb.Locals)
			for _, blk := range hb.Blocks {
				if blk.Term.Kind == mir.TermCall && isLeaf[blk.Term.Callee.Fn.Item] {
					bases = append(bases, next)
					next += len(leaves[blk.Term.Callee.Fn.Item].Locals)
				}
			}
			nb, n := inlineLeaves(cfg, hb, func(id types.ItemID, args []types.GenericArg) *mir.Body {
				if len(args) != 1 {
					return nil
				}
				return leaves[id]
			})
			if p.Print(hb) != before {
				t.Fatalf("InlineLeaves changed its input")
			}
			if n != c.inlined {
				t.Fatalf("inlined %d calls, want %d:\n%s", n, c.inlined, p.Print(nb))
			}
			if err := validateSafe(nb, env); err != nil {
				t.Fatalf("inlined body does not validate: %v\n%s", err, p.Print(nb))
			}
			got := consumeLines(p, nb)
			if len(got) != len(c.want) {
				t.Fatalf("consumes %q, want %d of them:\n%s", got, len(c.want), p.Print(nb))
			}
			for i, w := range c.want {
				var splice, off int
				if _, err := fmt.Sscanf(w, "consume _{%d+%d}", &splice, &off); err == nil {
					rest := w[strings.Index(w, "}")+1:]
					w = fmt.Sprintf("consume _%d%s", bases[splice]+off, rest)
					if got[i] != w {
						t.Errorf("consume %d is %q, want %q:\n%s", i, got[i], w, p.Print(nb))
					}
				} else if !strings.HasPrefix(got[i], w) {
					t.Errorf("consume %d is %q, want a prefix %q", i, got[i], w)
				}
			}
			wantConsumesDefined(t, p, nb)
			// The driver cleans the inlined body before codegen.
			cb := CleanMIR(cfg, nb)
			if err := validateSafe(cb, env); err != nil {
				t.Fatalf("cleaned body does not validate: %v\n%s", err, p.Print(cb))
			}
			if got := consumeLines(p, cb); len(got) != len(c.want) {
				t.Errorf("cleaned body consumes %q, want %d of them", got, len(c.want))
			}
			wantConsumesDefined(t, p, cb)
			l.bodies["H"] = cb
			if on := pcRun(l); on != want {
				t.Errorf("inlined and cleaned H gives %s, not inlined %s", on, want)
			}
		})
	}
}

// TestCleanConsumeKeepsSource: a temporary built by a pure aggregate and
// only consumed keeps its assignment and scope end, in a body CleanMIR
// changes elsewhere.
func TestCleanConsumeKeepsSource(t *testing.T) {
	t.Parallel()
	for _, src := range []string{
		"H(): int {\n\tE() := E()\n\treturn 1\n}\n",
		"H(): int {\n\tE() := E()\n\tE() := E()\n\tvar a := 2\n\tb := a\n\treturn b\n}\n",
		"H(): int {\n\treturn match E() {\n\t\tE() { 3 }\n\t}\n}\n",
	} {
		l := pcLower(t, consumeDecls+src, pcOpt{fold: true})
		cfg := l.w.lowerCfg()
		p := &mir.Printer{Types: l.w.tab, Items: l.w.items}
		env := &mir.Env{Types: cfg.Types, Callee: cfg.callee, Known: cfg.Known}
		orig := l.body("H")
		want := pcRun(l)
		consumed := map[mir.LocalID]bool{}
		for _, blk := range orig.Blocks {
			for _, s := range blk.Stmts {
				if s.Kind == mir.StConsume {
					consumed[s.Place.Local] = true
				}
			}
		}
		if len(consumed) == 0 {
			t.Fatalf("no consume in:\n%s", p.Print(orig))
		}
		cb := CleanMIR(cfg, orig)
		if err := validateSafe(cb, env); err != nil {
			t.Fatalf("cleaned body does not validate: %v\n%s", err, p.Print(cb))
		}
		wantConsumesDefined(t, p, cb)
		for lc := range consumed {
			ends := 0
			for _, blk := range cb.Blocks {
				for _, s := range blk.Stmts {
					if s.Kind == mir.StScopeEnd && s.Local == lc {
						ends++
					}
				}
			}
			if ends == 0 {
				t.Errorf("the scope end of consumed _%d is gone:\n%s", lc, p.Print(cb))
			}
		}
		l.bodies["H"] = cb
		if on := pcRun(l); on != want {
			t.Errorf("cleaned H gives %s, not cleaned %s", on, want)
		}
	}
}

// TestCleanConsumeKeepsIndex: an index local read only by a consumed
// place's projection is not a dead temporary.
func TestCleanConsumeKeepsIndex(t *testing.T) {
	t.Parallel()
	l := pcLower(t, consumeDecls+"H(): int {\n\tE() := E()\n\treturn 1\n}\n", pcOpt{fold: true})
	tab := l.w.tab
	p := &mir.Printer{Types: tab, Items: l.w.items}
	var e types.TypeID
	for _, lc := range l.body("H").Locals {
		if tab.Get(lc.Type).Kind == types.KNamed {
			e = lc.Type
		}
	}
	if e == types.NoType {
		t.Fatal("no E local in H")
	}
	for _, depth := range []int{1, 2} {
		b := mir.NewBody(l.body("H").Item, source.Span{File: 1, Start: 0, End: 10}, types.Int)
		elem := e
		for range depth - 1 {
			elem = tab.Slice(elem)
		}
		xs := b.AddParam(tab.Slice(elem), 0, 0)
		var steps []mir.Projection
		var idx []mir.LocalID
		b0 := b.AddBlock(mir.OriginBody, mir.NoDefer)
		at := tab.Slice(elem)
		for d := range depth {
			i := b.AddLocal(mir.Local{Type: types.Int, Kind: mir.LocalTemp, Loop: mir.NoLoop})
			idx = append(idx, i)
			b.Blocks[b0].Stmts = append(b.Blocks[b0].Stmts, mir.Statement{Kind: mir.StAssign, Place: mir.LocalPlace(i),
				Rvalue: mir.Rvalue{Kind: mir.RvUse, A: mir.Imm(types.Int, uint64(d))}})
			at = tab.Get(at).Elem
			steps = append(steps, mir.Projection{Kind: mir.ProjIndex, A: uint32(i), Type: at})
		}
		// A dead pure temporary, so CleanMIR has work and returns a copy.
		dead := b.AddLocal(mir.Local{Type: types.Int, Kind: mir.LocalTemp, Loop: mir.NoLoop})
		b.Blocks[b0].Stmts = append(b.Blocks[b0].Stmts,
			mir.Statement{Kind: mir.StAssign, Place: mir.LocalPlace(dead), Rvalue: mir.Rvalue{Kind: mir.RvUse, A: mir.Imm(types.Int, 9)}},
			mir.Statement{Kind: mir.StConsume, Place: b.Place(xs, steps...)},
			mir.Statement{Kind: mir.StAssign, Place: mir.LocalPlace(mir.ReturnLocal), Rvalue: mir.Rvalue{Kind: mir.RvUse, A: mir.Imm(types.Int, 1)}})
		for _, i := range idx {
			b.Blocks[b0].Stmts = append(b.Blocks[b0].Stmts, mir.Statement{Kind: mir.StScopeEnd, Local: i})
		}
		b.Blocks[b0].Term = mir.Terminator{Kind: mir.TermReturn}
		env := &mir.Env{Types: tab}
		if err := validateSafe(b, env); err != nil {
			t.Fatalf("depth %d: input does not validate: %v\n%s", depth, err, p.Print(b))
		}
		cb := CleanMIR(&Config{Types: tab}, b)
		if cb == b {
			t.Fatalf("depth %d: CleanMIR changed nothing:\n%s", depth, p.Print(b))
		}
		if err := validateSafe(cb, env); err != nil {
			t.Fatalf("depth %d: cleaned body does not validate: %v\n%s", depth, err, p.Print(cb))
		}
		wantConsumesDefined(t, p, cb)
		text := p.Print(cb)
		for _, i := range idx {
			if !strings.Contains(text, fmt.Sprintf("scope_end _%d", i)) {
				t.Errorf("depth %d: the scope end of index _%d is gone:\n%s", depth, i, text)
			}
		}
		if strings.Contains(text, fmt.Sprintf("_%d = ", dead)) {
			t.Errorf("depth %d: the dead temporary _%d stays:\n%s", depth, dead, text)
		}
	}
}

// consumeE is the type E of consumeDecls, from a lowered body's local.
func consumeE(t *testing.T, l *lowered) types.TypeID {
	t.Helper()
	for _, lc := range l.body("Whole").Locals {
		if lc.Type != types.Int {
			return lc.Type
		}
	}
	t.Fatal("no E local in Whole")
	return types.NoType
}

// TestInlineConsumeIndexed: a leaf consuming xs[i] (i a parameter, or a
// temporary copy of one) inlines to a consume of the inlined xs indexed by
// the inlined i, which CleanMIR keeps assigned.
func TestInlineConsumeIndexed(t *testing.T) {
	t.Parallel()
	for _, viaTemp := range []bool{false, true} {
		l := pcLower(t, consumeDecls+"H(): int {\n\treturn Whole(E(), 1)\n}\n", pcOpt{fold: true})
		cfg := l.w.lowerCfg()
		tab := l.w.tab
		p := &mir.Printer{Types: tab, Items: l.w.items}
		env := &mir.Env{Types: cfg.Types, Callee: cfg.callee, Known: cfg.Known}
		e := consumeE(t, l)
		leafItem := l.body("Take").Item
		sp := source.Span{File: 1, Start: 0, End: 10}

		// L(xs: []E, i: int): int { consume xs[i]; return 1 }
		lb := mir.NewBody(leafItem, sp, types.Int)
		xs := lb.AddParam(tab.Slice(e), 0, 0)
		i := lb.AddParam(types.Int, 0, 0)
		b0 := lb.AddBlock(mir.OriginBody, mir.NoDefer)
		at := i
		if viaTemp {
			at = lb.AddLocal(mir.Local{Type: types.Int, Kind: mir.LocalTemp, Loop: mir.NoLoop})
			lb.Blocks[b0].Stmts = append(lb.Blocks[b0].Stmts, mir.Statement{Kind: mir.StAssign, Place: mir.LocalPlace(at),
				Rvalue: mir.Rvalue{Kind: mir.RvUse, A: mir.Copy(mir.LocalPlace(i))}})
		}
		lb.Blocks[b0].Stmts = append(lb.Blocks[b0].Stmts,
			mir.Statement{Kind: mir.StConsume, Place: lb.Place(xs, mir.Projection{Kind: mir.ProjIndex, A: uint32(at), Type: e})},
			mir.Statement{Kind: mir.StAssign, Place: mir.LocalPlace(mir.ReturnLocal), Rvalue: mir.Rvalue{Kind: mir.RvUse, A: mir.Imm(types.Int, 1)}})
		if viaTemp {
			lb.Blocks[b0].Stmts = append(lb.Blocks[b0].Stmts, mir.Statement{Kind: mir.StScopeEnd, Local: at})
		}
		lb.Blocks[b0].Term = mir.Terminator{Kind: mir.TermReturn, Exit: mir.ExitNormal}

		// H(ys: []E, k: int): int { r := L[int](ys, k + 0); return r }, the
		// caller's own index projection first.
		hb := mir.NewBody(l.body("H").Item, sp, types.Int)
		ys := hb.AddParam(tab.Slice(e), 0, 0)
		k := hb.AddParam(types.Int, 0, 0)
		r := hb.AddLocal(mir.Local{Type: types.Int, Kind: mir.LocalTemp, Loop: mir.NoLoop})
		c0 := hb.AddBlock(mir.OriginBody, mir.NoDefer)
		c1 := hb.AddBlock(mir.OriginBody, mir.NoDefer)
		own := hb.Place(ys, mir.Projection{Kind: mir.ProjIndex, A: uint32(k), Type: e})
		hb.Blocks[c0].Stmts = []mir.Statement{{Kind: mir.StConsume, Place: own}}
		hb.Blocks[c0].Term = mir.Terminator{Kind: mir.TermCall, Target: c1, Spawn: mir.NoLocal, Dest: mir.LocalPlace(r),
			Callee: mir.Callee{Kind: mir.CallDirect, Fn: mir.FnRef{Item: leafItem, Args: hb.AddGenericArgs(types.TypeArg(types.Int))}},
			Args:   hb.AddArgs(mir.Arg{Operand: mir.Copy(mir.LocalPlace(ys)), Mode: mir.ArgCopy}, mir.Arg{Operand: mir.Copy(mir.LocalPlace(k)), Mode: mir.ArgCopy})}
		hb.Blocks[c1].Stmts = []mir.Statement{{Kind: mir.StAssign, Place: mir.LocalPlace(mir.ReturnLocal), Rvalue: mir.Rvalue{Kind: mir.RvUse, A: mir.Copy(mir.LocalPlace(r))}}}
		hb.Blocks[c1].Term = mir.Terminator{Kind: mir.TermReturn, Exit: mir.ExitNormal}

		base := len(hb.Locals)
		nb, n := inlineLeaves(cfg, hb, func(id types.ItemID, args []types.GenericArg) *mir.Body {
			if id == leafItem && len(args) == 1 {
				return lb
			}
			return nil
		})
		if n != 1 {
			t.Fatalf("viaTemp %v: inlined %d calls, want 1:\n%s", viaTemp, n, p.Print(nb))
		}
		if err := validateSafe(nb, env); err != nil {
			t.Fatalf("viaTemp %v: inlined body does not validate: %v\n%s", viaTemp, err, p.Print(nb))
		}
		want := []string{"consume _1[_2]", fmt.Sprintf("consume _%d[_%d]", base+int(xs), base+int(at))}
		if got := consumeLines(p, nb); fmt.Sprint(got) != fmt.Sprint(want) {
			t.Errorf("viaTemp %v: consumes %q, want %q:\n%s", viaTemp, got, want, p.Print(nb))
		}
		wantConsumesDefined(t, p, nb)
		cb := CleanMIR(cfg, nb)
		if err := validateSafe(cb, env); err != nil {
			t.Fatalf("viaTemp %v: cleaned body does not validate: %v\n%s", viaTemp, err, p.Print(cb))
		}
		if got := consumeLines(p, cb); len(got) != 2 {
			t.Errorf("viaTemp %v: cleaned body consumes %q, want 2", viaTemp, got)
		}
		wantConsumesDefined(t, p, cb)
	}
}

// TestCleanConsumeIsAMention: the scope-end sweep drops the scope end of a
// temporary nothing else names; a consume names its place's local and
// index locals, so their scope ends stay.
func TestCleanConsumeIsAMention(t *testing.T) {
	t.Parallel()
	l := pcLower(t, consumeDecls+"H(): int {\n\treturn Whole(E(), 1)\n}\n", pcOpt{fold: true})
	tab := l.w.tab
	p := &mir.Printer{Types: tab, Items: l.w.items}
	e := consumeE(t, l)
	b := mir.NewBody(l.body("H").Item, source.Span{File: 1, Start: 0, End: 10}, types.Int)
	xs := b.AddLocal(mir.Local{Type: tab.Slice(e), Kind: mir.LocalTemp, Loop: mir.NoLoop})
	i := b.AddLocal(mir.Local{Type: types.Int, Kind: mir.LocalTemp, Loop: mir.NoLoop})
	whole := b.AddLocal(mir.Local{Type: e, Kind: mir.LocalTemp, Loop: mir.NoLoop})
	dead := b.AddLocal(mir.Local{Type: types.Int, Kind: mir.LocalTemp, Loop: mir.NoLoop})
	b0 := b.AddBlock(mir.OriginBody, mir.NoDefer)
	b.Blocks[b0].Stmts = []mir.Statement{
		{Kind: mir.StAssign, Place: mir.LocalPlace(dead), Rvalue: mir.Rvalue{Kind: mir.RvUse, A: mir.Imm(types.Int, 9)}},
		{Kind: mir.StConsume, Place: b.Place(xs, mir.Projection{Kind: mir.ProjIndex, A: uint32(i), Type: e})},
		{Kind: mir.StConsume, Place: mir.LocalPlace(whole)},
		{Kind: mir.StAssign, Place: mir.LocalPlace(mir.ReturnLocal), Rvalue: mir.Rvalue{Kind: mir.RvUse, A: mir.Imm(types.Int, 1)}},
		{Kind: mir.StScopeEnd, Local: dead},
		{Kind: mir.StScopeEnd, Local: whole},
		{Kind: mir.StScopeEnd, Local: i},
		{Kind: mir.StScopeEnd, Local: xs},
	}
	b.Blocks[b0].Term = mir.Terminator{Kind: mir.TermReturn, Exit: mir.ExitNormal}
	cb := CleanMIR(&Config{Types: tab}, b)
	if cb == b {
		t.Fatalf("CleanMIR changed nothing:\n%s", p.Print(b))
	}
	text := p.Print(cb)
	for _, lc := range []mir.LocalID{xs, i, whole} {
		if !strings.Contains(text, fmt.Sprintf("scope_end _%d\n", lc)) {
			t.Errorf("the scope end of consumed _%d is gone:\n%s", lc, text)
		}
	}
	if strings.Contains(text, fmt.Sprintf("scope_end _%d\n", dead)) {
		t.Errorf("the scope end of dead _%d stays:\n%s", dead, text)
	}
}
