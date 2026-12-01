// Why: release --pgo-gen builds an instrumented program whose run records
// how often each function is entered and each branch is taken, for a later
// --pgo build.
//
// What: planCounters (the counter walk that fixes a function's counter
// count n), planVP (the indirect-call site walk), the per-function counter
// arrays S.pgo / S.pgovp (defineCounters), entry/edge/VP recording (bump,
// entryCounter, edge, recordVP), and the support pack's std.rt.ProfileTable,
// ProfileVPTable and ProfileVPTargets.
//
// How: counter 0 is the entry, then one counter per outgoing edge of each
// conditional terminator (a TermSwitch, or a TermCall with an error edge).
// Indirect TermCall sites (CallValue without spawn) get 5 u64 VP words each:
// [total, addr0, count0, addr1, count1]. The tables hold one entry per
// instrumented function, sorted by key (symbol), with a checksum of the CFG.

package codegen

import (
	"sort"

	"mk/internal/llvm"
	"mk/internal/mir"
	"mk/internal/pgo"
	"mk/internal/source"
	"mk/internal/types"
)

// vpWordsPerSite is the number of u64 slots allocated per indirect call site:
// [total, addr0, count0, addr1, count1].
const vpWordsPerSite = 5

// vpPlan is a function's indirect-call value-profile site layout: site[b] is
// the zero-based site index of block b's indirect TermCall, or -1 otherwise.
type vpPlan struct {
	n    int
	site []int32
}

// isIndirectCall reports whether block b's terminator is a synchronous indirect call.
func isIndirectCall(t *mir.Terminator) bool {
	return t.Kind == mir.TermCall && t.Callee.Kind == mir.CallValue && t.Spawn == mir.NoLocal
}

// planVP walks a body's blocks in order and numbers indirect TermCall sites.
func planVP(b *mir.Body) vpPlan {
	p := vpPlan{site: make([]int32, len(b.Blocks))}
	for i := range b.Blocks {
		if isIndirectCall(&b.Blocks[i].Term) {
			p.site[i] = int32(p.n)
			p.n++
			continue
		}
		p.site[i] = -1
	}
	return p
}

// counterPlan is a function's counter layout: counter 0 is the entry;
// then, for each MIR block in order whose terminator is conditional (a
// TermSwitch, or a TermCall with an error edge), one counter per outgoing
// edge in mir.Successors order. base[b] is the first counter of block b's
// edges, or -1 when b's terminator is not counted. Trap edges are codegen's
// own and never counted. The walk reads only the block structure, which is
// what CFGChecksum hashes, so equal checksums give equal plans.
type counterPlan struct {
	n    int
	base []int32
}

// countedEdges is the number of counters a terminator gets: its successors
// when it is conditional, else 0.
func countedEdges(b *mir.Body, id mir.BlockID, buf []mir.BlockID) int {
	t := &b.Blocks[id].Term
	switch {
	case t.Kind == mir.TermSwitch:
		return len(b.Successors(id, buf[:0]))
	case t.Kind == mir.TermCall && t.HasErr && t.Spawn == mir.NoLocal:
		return 2
	case t.Kind == mir.TermTailCall:
		return 0 // no successor to count
	}
	return 0
}

// planCounters is the counter walk over an instance body.
func planCounters(b *mir.Body) counterPlan {
	p := counterPlan{n: 1, base: make([]int32, len(b.Blocks))}
	var buf []mir.BlockID
	for i := range b.Blocks {
		k := countedEdges(b, mir.BlockID(i), buf)
		if k == 0 {
			p.base[i] = -1
			continue
		}
		p.base[i] = int32(p.n)
		p.n += k
	}
	return p
}

// pgoChecksum is the record checksum of a body: the first 16 bytes of its
// CFGChecksum.
func pgoChecksum(b *mir.Body) source.Hash128 { return b.CFGChecksum().Trunc128() }

// counterName is the symbol of S's counter array.
func counterName(sym string) string { return sym + ".pgo" }

// vpSlotsName is the symbol of S's indirect-call value-profile slot array.
func vpSlotsName(sym string) string { return sym + ".pgovp" }

// counterAttrs are the attributes of a counter array, defined (init not
// zero) or declared: hidden external on ELF, dso_local on COFF, so the
// native support pack's ProfileTable reaches it in every pack, ThinLTO
// bitcode included (like the FuncTable descriptors).
func (g *packGen) counterAttrs(n int, define bool) llvm.GlobalAttrs {
	m := g.m
	t := m.Array(uint64(n), m.I(64))
	a := llvm.GlobalAttrs{Linkage: llvm.External, Visibility: llvm.Hidden, DSOLocal: true, Align: 8, Type: t}
	if g.cfg.Target.OS == types.OSWindows {
		a.Visibility = llvm.Default
	}
	if define {
		a.Init = m.ZeroInit(t)
	} else {
		a.Type = m.I(64)
	}
	return a
}

// fnPGO is one member's PGO state: its counter and VP plans, its counter
// globals (--pgo-gen), and the counts/VP sites the profile holds for it (--pgo=).
type fnPGO struct {
	plan   counterPlan
	vp     vpPlan
	cnt    llvm.Value
	vpCnt  llvm.Value
	gen    bool
	counts []uint64
	vpData map[uint32]pgo.VPSite
}

// pgoOf computes Funcs[fi]'s PGO state before its header is defined: the
// plan when counters are added or a profile is applied, and the profile's
// counts (pgo_use.go). nil when neither is configured.
func (g *packGen) pgoOf(fi int) *fnPGO {
	if !g.cfg.PGOGen && g.cfg.PGO == nil {
		return nil
	}
	if p, ok := g.pgo[fi]; ok {
		return p
	}
	f := &g.u.Funcs[fi]
	p := &fnPGO{plan: planCounters(f.Body), vp: planVP(f.Body), gen: g.cfg.PGOGen}
	if g.cfg.PGO != nil {
		g.lookupProfile(f, p)
	}
	g.pgo[fi] = p
	return p
}

// defineCounters defines S.pgo (and S.pgovp when S has indirect calls) for
// an instrumented member.
func (g *packGen) defineCounters(fi int, p *fnPGO) {
	sym := g.u.Funcs[fi].Symbol
	gl := g.m.AddGlobal(counterName(sym), g.counterAttrs(p.plan.n, true))
	p.cnt = g.m.GlobalRef(gl)
	if p.vp.n > 0 {
		vgl := g.m.AddGlobal(vpSlotsName(sym), g.counterAttrs(p.vp.n*vpWordsPerSite, true))
		p.vpCnt = g.m.GlobalRef(vgl)
	}
}

// vpRecordFn emits once per pack the private helper updating one site's top-2
// indirect-call target counters in [total, addr0, count0, addr1, count1].
func (g *packGen) vpRecordFn() *llvm.Function {
	if g.pgoVPFn != nil {
		return g.pgoVPFn
	}
	m := g.m
	i64, ptr := m.I(64), m.Ptr()
	fn := m.AddFunction("mk.pgo.vp", llvm.FuncSig{
		Linkage: llvm.Internal,
		Ret:     m.Void(),
		Params:  []llvm.Type{ptr, i64},
		FnAttrs: g.fnAttrs(types.Void).Flag("nounwind"),
	})
	g.extraFns = append(g.extraFns, fn)
	g.pgoVPFn = fn

	entry := fn.NewBlock("entry")
	check0 := fn.NewBlock("check0")
	hit0 := fn.NewBlock("hit0")
	check1 := fn.NewBlock("check1")
	hit1 := fn.NewBlock("hit1")
	empty0 := fn.NewBlock("empty0")
	fill0 := fn.NewBlock("fill0")
	empty1 := fn.NewBlock("empty1")
	fill1 := fn.NewBlock("fill1")
	evict := fn.NewBlock("evict")
	dec0 := fn.NewBlock("dec0")
	dec1 := fn.NewBlock("dec1")
	done := fn.NewBlock("done")

	slot, target := fn.Param(0), fn.Param(1)
	zero, one := m.ConstInt(i64, 0), m.ConstInt(i64, 1)
	gep := func(b *llvm.Block, off uint64) llvm.Value {
		if off == 0 {
			return slot
		}
		return b.GEPBytes(slot, m.ConstInt(i64, off), true)
	}

	tot := entry.Load(i64, slot, 8)
	entry.Store(entry.Bin(llvm.Add, tot, one, 0), slot, 8)
	entry.CondBr(entry.ICmp(llvm.IEQ, target, zero), done, check0)

	pAddr0 := gep(check0, 8)
	a0 := check0.Load(i64, pAddr0, 8)
	check0.CondBr(check0.ICmp(llvm.IEQ, a0, target), hit0, check1)

	pCnt0Hit := gep(hit0, 16)
	hit0.Store(hit0.Bin(llvm.Add, hit0.Load(i64, pCnt0Hit, 8), one, 0), pCnt0Hit, 8)
	hit0.Br(done)

	pAddr1 := gep(check1, 24)
	a1 := check1.Load(i64, pAddr1, 8)
	check1.CondBr(check1.ICmp(llvm.IEQ, a1, target), hit1, empty0)

	pCnt1Hit := gep(hit1, 32)
	hit1.Store(hit1.Bin(llvm.Add, hit1.Load(i64, pCnt1Hit, 8), one, 0), pCnt1Hit, 8)
	hit1.Br(done)

	pCnt0 := gep(empty0, 16)
	c0 := empty0.Load(i64, pCnt0, 8)
	isE0 := empty0.Bin(llvm.Or, empty0.ICmp(llvm.IEQ, a0, zero), empty0.ICmp(llvm.IEQ, c0, zero), 0)
	empty0.CondBr(isE0, fill0, empty1)

	fill0.Store(target, gep(fill0, 8), 8)
	fill0.Store(one, gep(fill0, 16), 8)
	fill0.Br(done)

	pCnt1 := gep(empty1, 32)
	c1 := empty1.Load(i64, pCnt1, 8)
	isE1 := empty1.Bin(llvm.Or, empty1.ICmp(llvm.IEQ, a1, zero), empty1.ICmp(llvm.IEQ, c1, zero), 0)
	empty1.CondBr(isE1, fill1, evict)

	fill1.Store(target, gep(fill1, 24), 8)
	fill1.Store(one, gep(fill1, 32), 8)
	fill1.Br(done)

	evict.CondBr(evict.ICmp(llvm.IULE, c0, c1), dec0, dec1)

	// Guard against underflow under concurrent carrier updates.
	nextC0 := dec0.Select(dec0.ICmp(llvm.IUGT, c0, zero), dec0.Bin(llvm.Sub, c0, one, 0), zero)
	dec0.Store(nextC0, gep(dec0, 16), 8)
	dec0.Br(done)

	nextC1 := dec1.Select(dec1.ICmp(llvm.IUGT, c1, zero), dec1.Bin(llvm.Sub, c1, one, 0), zero)
	dec1.Store(nextC1, gep(dec1, 32), 8)
	dec1.Br(done)

	done.Ret(nil)
	return fn
}

// recordVP instruments an indirect call site in block fg.bi with a call to
// the pack's VP target tracker.
func (fg *fnGen) recordVP(fnPtr llvm.Value) {
	p := fg.pgo
	if p == nil || !p.gen || fg.bi < 0 || fg.bi >= len(p.vp.site) {
		return
	}
	site := p.vp.site[fg.bi]
	if site < 0 {
		return
	}
	m := fg.g.m
	addr := fg.cur.Cast(llvm.PtrToInt, fnPtr, m.I(64))
	slot := fg.gep(p.vpCnt, uint64(site)*vpWordsPerSite*8)
	helper := fg.g.vpRecordFn()
	fg.cur.Call(helper.Type(), helper.Ref(), []llvm.Value{slot, addr}, nil, llvm.Attrs{}, llvm.Attrs{}.Flag("nounwind"))
}

// bump increments counter k of the current function in the current block:
// a plain load, add and store (racy across carriers by design).
func (fg *fnGen) bump(k int) {
	m := fg.g.m
	i64 := m.I(64)
	at := fg.gep(fg.pgo.cnt, uint64(k)*8)
	v := fg.cur.Load(i64, at, 8)
	fg.cur.Store(fg.cur.Bin(llvm.Add, v, m.ConstInt(i64, 1), 0), at, 8)
}

// entryCounter puts counter 0's increment between the prologue and MIR block
// 0, in its own block (block 0 may be a loop header); it returns the block
// the entry branches to.
func (fg *fnGen) entryCounter() *llvm.Block {
	if fg.pgo == nil || !fg.pgo.gen {
		return fg.blocks[0]
	}
	cnt := fg.newBlock()
	save := fg.cur
	fg.cur = cnt
	fg.bump(0)
	cnt.Br(fg.blocks[0])
	fg.cur = save
	return cnt
}

// edge is the block a counted terminator's successor j branches to: target
// itself, or with --pgo-gen a split block that increments the edge's
// counter first. Successors that are not counted go to target.
func (fg *fnGen) edge(j int, target *llvm.Block) *llvm.Block {
	if fg.pgo == nil || !fg.pgo.gen || fg.pgo.plan.base[fg.bi] < 0 {
		return target
	}
	split := fg.newBlock()
	save := fg.cur
	fg.cur = split
	fg.bump(int(fg.pgo.plan.base[fg.bi]) + j)
	split.Br(target)
	fg.cur = save
	return split
}

// bumpEdge increments the counter of successor j of the current block's
// terminator in the current block (the error split of a call, whose ok and
// error blocks are already per edge).
func (fg *fnGen) bumpEdge(j int) {
	if fg.pgo == nil || !fg.pgo.gen || fg.pgo.plan.base[fg.bi] < 0 {
		return
	}
	fg.bump(int(fg.pgo.plan.base[fg.bi]) + j)
}

type profileEntry struct {
	fi      int
	sym     string
	sum     source.Hash128
	n       int
	vpSites int
}

// profileEntries collects every instrumented function sorted by symbol and
// checks uniqueness, fixing the canonical record indices shared by ProfileTable
// and ProfileVPTable.
func profileEntries(u *Unit, span source.Span) []profileEntry {
	var es []profileEntry
	for p := range u.Packs {
		for _, fi := range u.Packs[p] {
			f := &u.Funcs[fi]
			if f.Body == nil {
				continue
			}
			es = append(es, profileEntry{
				fi:      fi,
				sym:     f.Symbol,
				sum:     pgoChecksum(f.Body),
				n:       planCounters(f.Body).n,
				vpSites: planVP(f.Body).n,
			})
		}
	}
	sort.Slice(es, func(i, j int) bool { return es[i].sym < es[j].sym })
	for i := 1; i < len(es); i++ {
		if es[i].sym == es[i-1].sym {
			source.ICEf(span, "codegen: two instrumented functions named %s", es[i].sym)
		}
	}
	return es
}

// emitConstSlice emits a support-pack function returning a slice backed by a
// constant global array (or the dangling empty slice when vals is empty).
func (s *support) emitConstSlice(g *packGen, sig *types.Signature, fnName, globalName string, elemT llvm.Type, vals []llvm.Value) {
	m := g.m
	i64 := m.I(64)
	fg := s.defineMk(g, sig, fnName)
	defer fg.done()
	out := fg.locals[mir.ReturnLocal]
	if len(vals) == 0 {
		fg.cur.Store(m.ConstIntToPtr(8), out.v, 8)
	} else {
		init := m.ConstArray(elemT, vals...)
		table := m.AddGlobal(globalName, llvm.GlobalAttrs{Linkage: llvm.Private, Constant: true,
			UnnamedAddr: true, Align: 8, Type: init.Ty, Init: init})
		fg.cur.Store(m.GlobalRef(table), out.v, 8)
	}
	fg.cur.Store(m.ConstInt(i64, uint64(len(vals))), fg.gep(out.v, 8), 8)
	fg.ret()
}

// profileTable is the support pack's std.rt.ProfileTable(): []ProfileRecord
// in a --pgo-gen build: one record { key: str, sum: [16]u8, counts: []u64 }
// per member of every pack, sorted by key (the symbol), its counts the
// pack's S.pgo array; the runtime writes them in table order, which is
// canonical. Outside --pgo-gen the table is empty.
func (s *support) profileTable(g *packGen, sig *types.Signature, u *Unit) {
	if !s.cfg.PGOGen {
		s.emptySlice(g, sig, "mk.std.rt.ProfileTable")
		return
	}
	m := g.m
	i64 := m.I(64)
	rec := g.tt.Get(sig.Result).Elem
	l := g.layout(rec)
	if len(l.Fields) != 3 || l.Fields[0].Offset != 0 || l.Fields[1].Offset != 16 || l.Fields[2].Offset != 32 || l.Shape.Size != 48 {
		source.ICEf(sig.Span, "codegen: ProfileRecord is not { key: str, sum: [16]u8, counts: []u64 } at 0, 16, 32 (48 bytes)")
	}
	es := profileEntries(u, sig.Span)
	recT := m.Struct(false, m.Ptr(), i64, m.Array(16, m.I(8)), m.Ptr(), i64)
	var vals []llvm.Value
	for _, e := range es {
		cnt := m.GlobalRef(m.AddGlobal(counterName(e.sym), g.counterAttrs(e.n, false)))
		vals = append(vals, m.ConstStruct(false, g.bytesGlobal([]byte(e.sym)), m.ConstInt(i64, uint64(len(e.sym))),
			m.Bytes(e.sum[:]), cnt, m.ConstInt(i64, uint64(e.n))))
	}
	s.emitConstSlice(g, sig, "mk.std.rt.ProfileTable", "mk.support.profile", recT, vals)
}

// profileVPTable emits std.rt.ProfileVPTable(): []ProfileVPRecord for functions
// with at least one indirect TermCall site in --pgo-gen builds.
func (s *support) profileVPTable(g *packGen, sig *types.Signature, u *Unit) {
	if !s.cfg.PGOGen {
		s.emptySlice(g, sig, "mk.std.rt.ProfileVPTable")
		return
	}
	m := g.m
	i32, ptr := m.I(32), m.Ptr()
	rec := g.tt.Get(sig.Result).Elem
	l := g.layout(rec)
	if len(l.Fields) != 3 || l.Fields[0].Offset != 0 || l.Fields[1].Offset != 4 || l.Fields[2].Offset != 8 || l.Shape.Size != 16 {
		source.ICEf(sig.Span, "codegen: ProfileVPRecord is not { rec_idx: u32, sites: u32, slots: *u64 } at 0, 4, 8 (16 bytes)")
	}
	es := profileEntries(u, sig.Span)
	recT := m.Struct(false, i32, i32, ptr)
	var vals []llvm.Value
	for recIdx, e := range es {
		if e.vpSites == 0 {
			continue
		}
		slots := m.GlobalRef(m.AddGlobal(vpSlotsName(e.sym), g.counterAttrs(e.vpSites*vpWordsPerSite, false)))
		vals = append(vals, m.ConstStruct(false, m.ConstInt(i32, uint64(recIdx)), m.ConstInt(i32, uint64(e.vpSites)), slots))
	}
	s.emitConstSlice(g, sig, "mk.std.rt.ProfileVPTable", "mk.support.profile_vp", recT, vals)
}

// profileVPTargets emits std.rt.ProfileVPTargets(): []ProfileVPTarget mapping
// runtime function entry addresses to LLVM PGO GUIDs in --pgo-gen builds.
func (s *support) profileVPTargets(g *packGen, sig *types.Signature, u *Unit) {
	if !s.cfg.PGOGen {
		s.emptySlice(g, sig, "mk.std.rt.ProfileVPTargets")
		return
	}
	m := g.m
	i64 := m.I(64)
	rec := g.tt.Get(sig.Result).Elem
	l := g.layout(rec)
	if len(l.Fields) != 2 || l.Fields[0].Offset != 0 || l.Fields[1].Offset != 8 || l.Shape.Size != 16 {
		source.ICEf(sig.Span, "codegen: ProfileVPTarget is not { addr: u64, guid: u64 } at 0, 8 (16 bytes)")
	}
	es := profileEntries(u, sig.Span)
	recT := m.Struct(false, i64, i64)
	var vals []llvm.Value
	for _, e := range es {
		f := &u.Funcs[e.fi]
		if !f.AddrTaken {
			continue
		}
		lk, vis, dso := g.linkage(f)
		ls := g.funcSigOf(e.fi)
		decl := m.DeclareAs(f.Symbol, g.funcSig(ls, lk, vis, dso, llvm.Attrs{}.Flag("nounwind")))
		vals = append(vals, m.ConstStruct(false, m.ConstPtrToInt(m.FuncRef(decl)), m.ConstInt(i64, pgo.GUID(f.Symbol))))
	}
	s.emitConstSlice(g, sig, "mk.std.rt.ProfileVPTargets", "mk.support.profile_vp_targets", recT, vals)
}
