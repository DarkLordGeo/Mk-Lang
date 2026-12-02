// Why: a function value, a const or a var initialiser may name an instance
// that shares another instance's body, and that sharing instance has no
// symbol of its own; every such reference must name the shared body, and
// the shared body must keep the C ABI when any reference takes its address.
//
// What: TestNativeSharedBodyReferences and TestNativeSharedBodyABI.
//
// How: builds units where Pred(Trio): Trio has the body and PredShared is an
// instance whose Alias is Pred, references PredShared from each site that
// turns an instance into a symbol (fn value, scalar const operand, aggregate
// const, var initialiser, direct call, the call from another pack), with and
// without Unit.Lookup, emits the pack for Windows and Linux and checks the
// object names Pred and never PredShared; then checks Pred's internal ABI
// is dropped exactly when some reference takes PredShared's address.

package native

import (
	"bytes"
	"testing"

	"mk/internal/mir"
	"mk/internal/types"
)

// sharedUnit is a unit with Pred (the body), PredShared (an instance sharing
// Pred's body) and the bodies extra adds, which reference PredShared.
type sharedUnit struct {
	e      *testEnv
	trio   types.TypeID
	fnT    types.TypeID
	pred   types.ItemID
	shared types.ItemID
}

func newSharedUnit() *sharedUnit {
	e := newTestEnv()
	trio := e.structT("Trio", types.I64, types.I64, types.I64)
	s := &sharedUnit{e: e, trio: trio}
	s.fnT = e.tt.Fn(types.FnType{Params: []types.FnParam{{Type: trio}}, Result: trio})
	s.pred = e.fn("Pred", []types.TypeID{trio}, trio, 0)
	s.shared = e.fn("PredShared", []types.TypeID{trio}, trio, 0)
	return s
}

// fnConst is a const of the fn type whose one word names PredShared.
func (s *sharedUnit) fnConst() types.ConstID {
	return s.e.consts.Intern(types.ConstValue{Type: s.fnT, Align: 8, Bytes: make([]byte, 8),
		Relocs: []types.Reloc{{Offset: 0, Kind: types.RelocFn, Fn: types.FnRef{Item: s.shared}}}})
}

// build makes the unit: Pred in pack predPack, then each body in packs
// (index i in pack packs[i]), then PredShared with Alias pointing at Pred.
// lookup false leaves Unit.Lookup nil, as the driver does.
func (s *sharedUnit) build(predPack int, bodies []*mir.Body, packs []int, lookup bool) *Unit {
	e := s.e
	pb := e.body(s.pred)
	pb.assign(place(0), use(mir.Copy(place(1))), pb.at(1, 1))
	pb.ret(pb.at(1, 2))
	all := append([]*mir.Body{pb.b}, bodies...)
	where := append([]int{predPack}, packs...)
	npacks := 0
	for _, p := range where {
		npacks = max(npacks, p+1)
	}
	u := &Unit{Packs: make([][]int, npacks)}
	byItem := map[types.ItemID]int{}
	for i, b := range all {
		it := e.items.Get(b.Item)
		u.Packs[where[i]] = append(u.Packs[where[i]], len(u.Funcs))
		byItem[b.Item] = len(u.Funcs)
		u.Funcs = append(u.Funcs, Func{Symbol: "mk." + it.Key.String(), Key: it.Key.String(), Item: b.Item, Body: b, Pack: where[i]})
	}
	byItem[s.shared] = len(u.Funcs)
	u.Funcs = append(u.Funcs, Func{Symbol: "mk.main.PredShared", Key: "main.PredShared", Item: s.shared, Pack: -1, Alias: 1})
	if lookup {
		u.Lookup = func(item types.ItemID, _ []types.GenericArg) (int, bool) {
			i, ok := byItem[item]
			return i, ok
		}
	}
	return u
}

// user is a body User(Trio): Trio that returns its argument after ref adds
// its reference to PredShared.
func (s *sharedUnit) user(name string, ref func(f *fnb)) *mir.Body {
	f := s.e.body(s.e.fn(name, []types.TypeID{s.trio}, s.trio, 0))
	ref(f)
	f.assign(place(0), use(mir.Copy(place(1))), f.at(9, 1))
	f.ret(f.at(9, 2))
	return f.b
}

func (s *sharedUnit) fnValue(f *fnb) {
	l := f.local(s.fnT)
	f.assign(place(l), mir.Rvalue{Kind: mir.RvFnRef, Fn: mir.FnRef{Item: s.shared}}, f.at(2, 1))
}

func (s *sharedUnit) scalarConst(f *fnb) {
	l := f.local(s.fnT)
	f.assign(place(l), use(mir.Const(s.fnT, s.fnConst())), f.at(3, 1))
}

func (s *sharedUnit) aggregateConst(f *fnb) {
	e := s.e
	holder := e.structT("Holder", s.fnT, types.I64, s.fnT)
	c := e.consts.Intern(types.ConstValue{Type: holder, Align: 8, Bytes: make([]byte, 24),
		Relocs: []types.Reloc{
			{Offset: 0, Kind: types.RelocFn, Fn: types.FnRef{Item: s.shared}},
			{Offset: 16, Kind: types.RelocFn, Fn: types.FnRef{Item: s.shared}},
		}})
	l := f.local(holder)
	f.assign(place(l), use(mir.Const(holder, c)), f.at(4, 1))
}

func (s *sharedUnit) directCall(f *fnb) {
	l := f.local(s.trio)
	after := f.newBlock()
	f.term(mir.Terminator{Kind: mir.TermCall, Spawn: mir.NoLocal,
		Callee: mir.Callee{Kind: mir.CallDirect, Fn: mir.FnRef{Item: s.shared}},
		Args:   f.b.AddArgs(mir.Arg{Mode: mir.ArgMove, Operand: mir.Copy(place(1))}),
		Dest:   place(l), Target: after, Span: f.at(5, 1)})
	f.cur = after
}

func (s *sharedUnit) valueCall(f *fnb) {
	fp := f.local(s.fnT)
	f.assign(place(fp), mir.Rvalue{Kind: mir.RvFnRef, Fn: mir.FnRef{Item: s.shared}}, f.at(6, 1))
	l := f.local(s.trio)
	after := f.newBlock()
	f.term(mir.Terminator{Kind: mir.TermCall, Spawn: mir.NoLocal,
		Callee: mir.Callee{Kind: mir.CallValue, Value: mir.Copy(place(fp))},
		Args:   f.b.AddArgs(mir.Arg{Mode: mir.ArgMove, Operand: mir.Copy(place(1))}),
		Dest:   place(l), Target: after, Span: f.at(6, 2)})
	f.cur = after
}

func TestNativeSharedBodyReferences(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name     string
		predPack int // Pred's pack; the user is always in pack 0
		ref      func(s *sharedUnit, f *fnb)
		global   bool // a var global in pack 0 holds PredShared
	}{
		{"fn value", 0, (*sharedUnit).fnValue, false},
		{"fn value called", 0, (*sharedUnit).valueCall, false},
		{"scalar const", 0, (*sharedUnit).scalarConst, false},
		{"aggregate const", 0, (*sharedUnit).aggregateConst, false},
		{"direct call", 0, (*sharedUnit).directCall, false},
		{"var initialiser", 0, func(*sharedUnit, *fnb) {}, true},
		{"fn value, body in another pack", 1, (*sharedUnit).fnValue, false},
		{"scalar const, body in another pack", 1, (*sharedUnit).scalarConst, false},
		{"aggregate const, body in another pack", 1, (*sharedUnit).aggregateConst, false},
		{"direct call, body in another pack", 1, (*sharedUnit).directCall, false},
		{"var initialiser, body in another pack", 1, func(*sharedUnit, *fnb) {}, true},
	}
	for _, c := range cases {
		for _, lookup := range []bool{true, false} {
			for _, target := range []types.Target{types.X86_64Windows, types.X86_64Linux} {
				s := newSharedUnit()
				user := s.user("User", func(f *fnb) { c.ref(s, f) })
				u := s.build(c.predPack, []*mir.Body{user}, []int{0}, lookup)
				if c.global {
					g := s.e.item("Hook", types.KindGlobal, &types.GlobalDecl{Type: s.fnT, Value: s.fnConst(), HasValue: true})
					u.Globals = []Global{{Item: g, Pack: 0, Define: true}}
				}
				obj := emitPackObj(t, s.e, u, Config{Target: target, Profile: types.Dev})
				if bytes.Contains(obj, []byte("PredShared")) {
					t.Errorf("%s (lookup %v) %s: the object names the sharing instance mk.main.PredShared, which nothing defines", c.name, lookup, target.Name)
				}
				if !bytes.Contains(obj, []byte("mk.main.Pred")) {
					t.Errorf("%s (lookup %v) %s: the object does not name the shared body mk.main.Pred", c.name, lookup, target.Name)
				}
			}
		}
	}
}

func TestNativeSharedBodyABI(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name     string
		refs     []func(s *sharedUnit, f *fnb)
		global   bool
		internal bool // Pred keeps the internal ABI
	}{
		{"direct calls only", []func(*sharedUnit, *fnb){(*sharedUnit).directCall}, false, true},
		{"fn value", []func(*sharedUnit, *fnb){(*sharedUnit).directCall, (*sharedUnit).fnValue}, false, false},
		{"scalar const", []func(*sharedUnit, *fnb){(*sharedUnit).directCall, (*sharedUnit).scalarConst}, false, false},
		{"aggregate const", []func(*sharedUnit, *fnb){(*sharedUnit).directCall, (*sharedUnit).aggregateConst}, false, false},
		{"var initialiser", []func(*sharedUnit, *fnb){(*sharedUnit).directCall}, true, false},
	}
	for _, c := range cases {
		for _, lookup := range []bool{true, false} {
			for _, target := range []types.Target{types.X86_64Windows, types.X86_64Linux} {
				s := newSharedUnit()
				// The caller is in pack 0 with Pred; each address-taking
				// reference is in pack 1, so pack 0's own bodies never
				// show it.
				bodies := []*mir.Body{s.user("Caller", func(f *fnb) { c.refs[0](s, f) })}
				packs := []int{0}
				for i, r := range c.refs[1:] {
					bodies = append(bodies, s.user("Taker"+string(rune('A'+i)), func(f *fnb) { r(s, f) }))
					packs = append(packs, 1)
				}
				u := s.build(0, bodies, packs, lookup)
				if len(u.Packs) < 2 {
					u.Packs = append(u.Packs, nil)
				}
				if c.global {
					g := s.e.item("Hook", types.KindGlobal, &types.GlobalDecl{Type: s.fnT, Value: s.fnConst(), HasValue: true})
					u.Globals = []Global{{Item: g, Pack: 1, Define: true}}
				}
				cfg := Config{Target: target, Profile: types.Dev}
				pe := newPackEmit(u, 0, s.e, cfg)
				if got := pe.internalABI(0); got != c.internal {
					t.Errorf("%s (lookup %v) %s: internalABI(Pred) = %v, want %v", c.name, lookup, target.Name, got, c.internal)
				}
				// Both packs emit: Pred's definition and every call agree.
				emitPackObj(t, s.e, u, cfg)
				res, err := EmitPack(u, 1, s.e, cfg)
				if err != nil {
					t.Errorf("%s (lookup %v) %s: pack 1: %v", c.name, lookup, target.Name, err)
				} else if res.FallbackReason != "" {
					t.Errorf("%s (lookup %v) %s: pack 1 fell back: %s", c.name, lookup, target.Name, res.FallbackReason)
				} else if bytes.Contains(res.Object, []byte("PredShared")) {
					t.Errorf("%s (lookup %v) %s: pack 1 names mk.main.PredShared", c.name, lookup, target.Name)
				}
			}
		}
	}
}
