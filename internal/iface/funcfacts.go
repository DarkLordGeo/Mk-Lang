// Why: per-pack codegen prekey localization and parallel monomorphization need
// precomputed per-function facts (SmallFn, ValueFn, parameter mutability,
// tail-call forwarding) and symbolic outgoing call/ref/global edges stored in
// .mki without decoding full MIR bodies.
//
// What: CallEdgeKind, CallEdge, FuncFacts, ComputeFuncFacts, and canonical
// .mki/.mkf encoding and decoding helpers.
//
// How: ComputeFuncFacts scans one MIR body once, normalizes and sorts its
// outgoing edges deterministically by kind, target key, and generic arguments,
// and write/read helpers serialize them inside Interface and FuncResult.

package iface

import (
	"bytes"
	"cmp"
	"slices"

	"mk/internal/mir"
	"mk/internal/source"
	"mk/internal/types"
)

// smallFnOps matches codegen's intrinsic local body operation threshold.
const smallFnOps = 32

// CallEdgeKind classifies a symbolic outgoing dependency recorded in .mki.
type CallEdgeKind uint8

const (
	EdgeCall   CallEdgeKind = iota // direct call or tail call
	EdgeFnRef                      // function value reference (RvFnRef or RelocFn)
	EdgeGlobal                     // global or section const reference
)

// CallEdge is one symbolic outgoing dependency from a function body in .mki.
type CallEdge struct {
	Kind   CallEdgeKind
	Target types.Key
	Args   []types.GenericArg
	Tail   bool
}

// FuncFacts holds precomputed codegen and mono facts for a lowered MIR body.
type FuncFacts struct {
	Has          bool
	SmallFn      bool   // locally small and inlinable candidate (ops <= 32, no loops/asms/naked)
	ValueFn      bool   // body references at least one fn value (EdgeFnRef)
	BodyOps      uint32 // MIR operations count (stmts + 1 per block)
	HasLoops     bool
	HasAsms      bool
	HasTailCall  bool
	TailForwards uint64 // bitmask of parameters forwarded whole in TermTailCall
	NonVarParams uint64 // bitmask of non-Var parameters (nonVarParams)
}

// ComputeFuncFacts extracts precomputed codegen facts and canonical outgoing
// call/fn-ref/global edges from b. Returns zero facts for a nil body.
func ComputeFuncFacts(items *types.Items, consts *types.ConstTable, b *mir.Body, naked bool) (FuncFacts, []CallEdge) {
	if b == nil || items == nil {
		return FuncFacts{}, nil
	}
	var ops uint32
	for bi := range b.Blocks {
		ops += uint32(len(b.Blocks[bi].Stmts)) + 1
	}
	facts := FuncFacts{
		Has:      true,
		BodyOps:  ops,
		HasLoops: len(b.Loops) > 0,
		HasAsms:  len(b.Asms) > 0,
		SmallFn:  !naked && len(b.Asms) == 0 && len(b.Loops) == 0 && ops <= smallFnOps,
	}
	facts.NonVarParams = nonVarParams(b)

	var edges []CallEdge
	seenConst := map[types.ConstID]bool{}
	var walkConst func(cid types.ConstID)
	walkConst = func(cid types.ConstID) {
		if cid == types.NoConst || consts == nil || seenConst[cid] {
			return
		}
		seenConst[cid] = true
		cv := consts.Get(cid)
		if cv == nil {
			return
		}
		for _, rl := range cv.Relocs {
			switch rl.Kind {
			case types.RelocData:
				walkConst(rl.Data)
			case types.RelocFn:
				if it := items.Get(rl.Fn.Item); it != nil {
					facts.ValueFn = true
					edges = append(edges, CallEdge{
						Kind:   EdgeFnRef,
						Target: it.Key,
						Args:   slices.Clone(rl.Fn.Args),
					})
				}
			}
		}
	}
	scanOp := func(o mir.Operand) {
		if o.Kind == mir.OpConst {
			walkConst(o.Const)
		}
	}

	for bi := range b.Blocks {
		blk := &b.Blocks[bi]
		for si := range blk.Stmts {
			st := &blk.Stmts[si]
			if st.Kind == mir.StAsm && int(st.Asm) < len(b.Asms) {
				for _, op := range b.Asms[st.Asm].Operands {
					scanOp(op.In)
					walkConst(op.Const)
					if op.Kind == mir.AsmSym && op.Sym != types.NoItem {
						if it := items.Get(op.Sym); it != nil {
							k := EdgeGlobal
							if _, isFn := it.Decl.(*types.FuncDecl); isFn {
								k = EdgeFnRef
								facts.ValueFn = true
							}
							edges = append(edges, CallEdge{Kind: k, Target: it.Key})
						}
					}
				}
				continue
			}
			if st.Kind != mir.StAssign {
				continue
			}
			rv := &st.Rvalue
			scanOp(rv.A)
			scanOp(rv.B)
			switch rv.Kind {
			case mir.RvFnRef:
				if it := items.Get(rv.Fn.Item); it != nil {
					facts.ValueFn = true
					args := slices.Clone(b.GenericArgs[rv.Fn.Args.Start:rv.Fn.Args.End()])
					edges = append(edges, CallEdge{Kind: EdgeFnRef, Target: it.Key, Args: args})
				}
			case mir.RvConstRef, mir.RvGlobalRef:
				if it := items.Get(rv.Item); it != nil {
					edges = append(edges, CallEdge{Kind: EdgeGlobal, Target: it.Key})
				}
			}
		}
		t := &blk.Term
		if t.Kind == mir.TermCall || t.Kind == mir.TermTailCall {
			isTail := t.Kind == mir.TermTailCall
			if isTail {
				facts.HasTailCall = true
			}
			for _, a := range b.Args[t.Args.Start:t.Args.End()] {
				scanOp(a.Operand)
				if isTail {
					o := a.Operand
					if (o.Kind == mir.OpCopy || o.Kind == mir.OpMove) && o.Place.Proj.Len == 0 &&
						o.Place.Local >= 1 && int(o.Place.Local) <= int(b.ParamCount) {
						facts.TailForwards |= 1 << min(int(o.Place.Local)-1, 63)
					}
				}
			}
			if t.Callee.Kind == mir.CallDirect {
				if it := items.Get(t.Callee.Fn.Item); it != nil {
					args := slices.Clone(b.GenericArgs[t.Callee.Fn.Args.Start:t.Callee.Fn.Args.End()])
					edges = append(edges, CallEdge{Kind: EdgeCall, Target: it.Key, Args: args, Tail: isTail})
				}
			}
		}
	}
	return facts, normalizeCallEdges(nil, edges)
}

type edgeSortItem struct {
	edge CallEdge
	args source.Hash
}

func normalizeCallEdges(h *Hasher, edges []CallEdge) []CallEdge {
	if len(edges) == 0 {
		return nil
	}
	items := make([]edgeSortItem, len(edges))
	for i, e := range edges {
		var ah source.Hash
		if len(e.Args) > 0 && h != nil {
			ah = h.GenericArgs(e.Args)
		} else if len(e.Args) > 0 {
			ah = edgeArgsKeyHash(e.Args)
		}
		items[i] = edgeSortItem{edge: e, args: ah}
	}
	slices.SortFunc(items, func(a, b edgeSortItem) int {
		return cmp.Or(
			cmp.Compare(a.edge.Kind, b.edge.Kind),
			a.edge.Target.Compare(b.edge.Target),
			bytes.Compare(a.args[:], b.args[:]),
			compareBool(a.edge.Tail, b.edge.Tail),
		)
	})
	out := make([]CallEdge, 0, len(items))
	for i, cur := range items {
		if i > 0 && equalEdgeSortItem(items[i-1], cur) {
			continue
		}
		out = append(out, cur.edge)
	}
	return out
}

func compareBool(a, b bool) int {
	if a == b {
		return 0
	}
	if !a && b {
		return -1
	}
	return 1
}

func equalEdgeSortItem(a, b edgeSortItem) bool {
	return a.edge.Kind == b.edge.Kind &&
		a.edge.Target == b.edge.Target &&
		a.edge.Tail == b.edge.Tail &&
		a.args == b.args
}

func edgeArgsKeyHash(args []types.GenericArg) source.Hash {
	h := source.NewHasher("mk.edgeargs.v1")
	h.Uvarint(uint64(len(args)))
	for _, a := range args {
		if a.IsConst {
			h.Bool(true)
			h.Uvarint(uint64(a.Const.Kind))
			h.Uvarint(uint64(a.Const.Param))
			h.Uvarint(uint64(a.Const.Value))
			h.Uvarint(uint64(a.Const.Type))
		} else {
			h.Bool(false)
			h.Uvarint(uint64(a.Type))
		}
	}
	return h.Sum()
}

func (w *walker) writeFuncFacts(f FuncFacts) {
	w.e.Bool(f.Has)
	if !f.Has {
		return
	}
	var flags uint64
	if f.SmallFn {
		flags |= 1 << 0
	}
	if f.ValueFn {
		flags |= 1 << 1
	}
	if f.HasLoops {
		flags |= 1 << 2
	}
	if f.HasAsms {
		flags |= 1 << 3
	}
	if f.HasTailCall {
		flags |= 1 << 4
	}
	w.e.Uvarint(flags)
	w.e.Uvarint(uint64(f.BodyOps))
	w.e.Uvarint(f.TailForwards)
	w.e.Uvarint(f.NonVarParams)
}

func readFuncFacts(d *Decoder) FuncFacts {
	if !d.Bool() {
		return FuncFacts{}
	}
	flags := d.Uvarint()
	ops := d.Uvarint()
	if ops > uint64(^uint32(0)) {
		d.Failf("func facts body ops overflow %d", ops)
		return FuncFacts{}
	}
	return FuncFacts{
		Has:          true,
		SmallFn:      flags&(1<<0) != 0,
		ValueFn:      flags&(1<<1) != 0,
		HasLoops:     flags&(1<<2) != 0,
		HasAsms:      flags&(1<<3) != 0,
		HasTailCall:  flags&(1<<4) != 0,
		BodyOps:      uint32(ops),
		TailForwards: d.Uvarint(),
		NonVarParams: d.Uvarint(),
	}
}

func (w *walker) writeCallEdges(edges []CallEdge) {
	sorted := normalizeCallEdges(w.h, edges)
	w.e.Uvarint(uint64(len(sorted)))
	for _, ed := range sorted {
		w.e.Uvarint(uint64(ed.Kind))
		w.key(ed.Target)
		w.e.Bool(ed.Tail)
		w.genericArgs(ed.Args)
	}
}

func (r *reader) readCallEdges(d *Decoder) []CallEdge {
	n := d.Count(3)
	if n == 0 {
		return nil
	}
	out := make([]CallEdge, n)
	for i := range out {
		kind := CallEdgeKind(d.U8())
		if kind > EdgeGlobal {
			d.Failf("call edge kind %d", kind)
			return nil
		}
		target := r.key(d)
		tail := d.Bool()
		args := r.readGenericArgs(d, 0)
		out[i] = CallEdge{
			Kind:   kind,
			Target: target,
			Args:   args,
			Tail:   tail,
		}
	}
	return out
}

// nonVarParams is the set of b's parameters that are not var: bit i for
// parameter i below 63, and bit 63 for parameter 63 and every one after it,
// set only when none of them is var, so no bit claims a var parameter.
func nonVarParams(b *mir.Body) uint64 {
	var set uint64
	high := true
	for i := 0; i < int(b.ParamCount); i++ {
		nonVar := !b.Locals[i+1].Var
		switch {
		case i < 63:
			if nonVar {
				set |= 1 << i
			}
		default:
			high = high && nonVar
		}
	}
	if high && int(b.ParamCount) > 63 {
		set |= 1 << 63
	}
	return set
}
