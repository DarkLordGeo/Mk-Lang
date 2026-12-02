// Why: no generated body, and no other test body, grows allocStored or the
// task flows after a block that read them ran, so the equivalence of
// solve's runs again needs bodies built to.
// What: the shapes arenaReadThenStore (a read out of an arena's memory),
// arenaWalkThenStore (a writable walk through an arena), spawnThenStore (a
// task's clause recorded, and grown, after a store it applies to, declared
// or inferred: spawnThenStoreBy) and spawnWalkThenStore (a clause whose
// cached walk passes an arena), with their libraries, and solveShapes, the
// table of them, which also lists the `x into p` shapes of
// solvedeps_into_test.go.
// How: each puts, behind a branch, the block that reads first in reverse
// postorder and the block that grows what it read second, on another path:
// allocStored and the flows are body-wide, so only a second run of the
// reading block sees the growth, and its entry does not change otherwise.
package borrow

import (
	"mk/internal/mir"
	"mk/internal/types"
)

// solveShapes are the bodies whose block entries depend on solve's runs
// again: an arena read before a store into it (allocMaking), a writable walk
// through an arena before a store into it (allocContent), a task's clause
// recorded after a store it applies to (the flow index), and that clause's
// q grown after it was applied (the clause): a `*q into p` or an `x into p`
// clause, declared or from an inferred callee's boundary Writes.
var solveShapes = []struct {
	name  string
	build func(k *kit) *mb
}{
	{"arena read", func(k *kit) *mb { return arenaReadThenStore(k, 1, 0, false) }},
	{"arena read, write", func(k *kit) *mb { return arenaReadThenStore(k, 1, 0, true) }},
	{"arena read x4", func(k *kit) *mb { return arenaReadThenStore(k, 4, 2, true) }},
	{"arena walk", func(k *kit) *mb { return arenaWalkThenStore(k, 1) }},
	{"arena walk x3", func(k *kit) *mb { return arenaWalkThenStore(k, 3) }},
	{"flow index", func(k *kit) *mb { return spawnThenStore(k, 1, false, false) }},
	{"flow index, write", func(k *kit) *mb { return spawnThenStore(k, 1, true, false) }},
	{"flow grows", func(k *kit) *mb { return spawnThenStore(k, 1, false, true) }},
	{"flow grows, write x2", func(k *kit) *mb { return spawnThenStore(k, 2, true, true) }},
	{"inferred flow grows", func(k *kit) *mb { return spawnThenStoreBy(k, 1, false, true, true) }},
	{"inferred flow grows, write x2", func(k *kit) *mb { return spawnThenStoreBy(k, 2, true, true, true) }},
	{"into flow grows", func(k *kit) *mb { return spawnIntoThenStore(k, 1, false, false) }},
	{"into flow grows, write x2", func(k *kit) *mb { return spawnIntoThenStore(k, 2, true, false) }},
	{"inferred into flow grows", func(k *kit) *mb { return spawnIntoThenStore(k, 1, false, true) }},
	{"inferred into flow grows, write x2", func(k *kit) *mb { return spawnIntoThenStore(k, 2, true, true) }},
	{"flow walk", func(k *kit) *mb { return spawnWalkThenStore(k, 1) }},
	{"flow walk x3", func(k *kit) *mb { return spawnWalkThenStore(k, 3) }},
}

// arenaLib declares MakeArena (an arena holding its argument's loan by its
// making), Arena.Put (`v into self`), Arena.Get (`from *self`) and
// Arena.Free.
func arenaLib(k *kit) {
	ri := refI32(k)
	mk := k.fn("MakeArena", []types.Param{k.param("r", ri)}, k.Arena, types.EmptyErrors)
	mk.Flows.Sources = []types.Source{{Param: 1}}
	k.method("Arena", "Put", types.ByShared, k.Arena, []types.Param{{Name: k.in.Intern("v"), Type: ri, Into: 1}}, types.Void, types.EmptyErrors)
	get := k.method("Arena", "Get", types.ByShared, k.Arena, nil, ri, types.EmptyErrors)
	get.Flows.Sources = []types.Source{{Param: 1, Behind: true}}
	k.method("Arena", "Free", types.ByValue, k.Arena, nil, types.Void, types.EmptyErrors)
}

// arenaReadThenStore is n arenas, each over its own x: per arena a branch
// whose first target, in reverse postorder, reads the arena (g := a.Get();
// x = 2 when write; Use(g)) and whose second puts &x into it. pad adds that
// many plain blocks after each branch, which read no arena.
func arenaReadThenStore(k *kit, n, pad int, write bool) *mb {
	k.lib()
	arenaLib(k)
	ri := refI32(k)
	ra := k.tab.Ref(k.Arena)
	m := k.body(k.sig("ReadThenStore", []types.Param{k.param("c", types.Bool)}, types.Void, types.EmptyErrors))
	for range n {
		x := m.user("x", types.I32, true)
		m.set(x, use(imm(types.I32, 1)))
		rx := m.user("rx", ri, false)
		m.set(rx, ref(m.local(x)))
		a := m.user("a", k.Arena, false)
		made := m.block()
		m.call(k.item("MakeArena"), nil, []mir.Arg{argCopy(m.local(rx))}, m.local(a), made)
		m.at(made)
		store, read, join := m.block(), m.block(), m.block()
		// The DFS visits store first, so read comes first in reverse
		// postorder.
		m.branch(cp(m.local(1)), store, read)

		m.at(read)
		g := m.user("g", ri, false)
		ta := m.temp(ra)
		m.set(ta, ref(m.local(a)))
		got := m.block()
		m.call(k.item("Arena.Get"), nil, []mir.Arg{argCopy(m.local(ta))}, m.local(g), got)
		m.at(got)
		m.end(ta)
		if write {
			m.set(x, use(imm(types.I32, 2)))
		}
		m.callv("Use", []types.TypeID{types.I32}, argCopy(m.local(g)))
		m.end(g)
		m.jump(join)

		m.at(store)
		ts := m.temp(ra)
		m.set(ts, ref(m.local(a)))
		m.callv("Arena.Put", nil, argCopy(m.local(ts)), argCopy(m.local(rx)))
		m.end(ts)
		m.jump(join)

		m.at(join)
		m.callv("Arena.Free", nil, argMove(m.local(a)))
		m.end(a, rx, x)
		for range pad {
			nb := m.block()
			m.jump(nb)
			m.at(nb)
			y := m.user("y", types.I32, false)
			m.set(y, use(imm(types.I32, 3)))
			m.end(y)
		}
	}
	m.ret(mir.ExitNormal)
	return m
}

// flowLib declares Put(c: &Cell[&i32], x: &i32 into c) and the task that
// reads the cell, Feed(q: &Cell[&i32], p: mut &i32), and returns the task's
// name: Feed declares `*q into p`; when inferred, FeedInferred declares no
// clause and stores B(q, *) into p by its boundary summary's Writes, as a
// private function whose flows are inferred does.
func flowLib(k *kit, inferred bool) (types.TypeID, string) {
	ri := refI32(k)
	cell := k.tab.Named(k.known.Cell, []types.GenericArg{types.TypeArg(ri)})
	rc := k.tab.Ref(cell)
	k.fn("Put", []types.Param{k.param("c", rc), {Name: k.in.Intern("x"), Type: ri, Into: 1}}, types.Void, types.EmptyErrors)
	ps := []types.Param{k.param("q", rc), k.param("p", k.tab.Mut(ri))}
	if inferred {
		feed := k.fn("FeedInferred", ps, types.Void, types.EmptyErrors)
		feed.Boundary = boundaryWrite(2, 2, 1, false)
		return cell, "FeedInferred"
	}
	feed := k.fn("Feed", ps, types.Void, types.EmptyErrors)
	feed.Flows.Stores = []types.Store{{From: 1, Into: 2}}
	return cell, "Feed"
}

// spawnThenStore is n rounds of: a task reading a cell spawned before a
// branch; the branch's first target in reverse postorder puts &v into the
// cell, its second spawns a second reader of the same cell into dst2. The
// second task's clause exists only after the first target ran, so only its
// second run stores &v into dst2 through it; with write, v is written while
// dst2 is still used after the join. With grow, the second target is a loop
// that points rq at a second cell after its spawn, so the second clause's q
// grows on the loop's second run, after the first target applied it.
func spawnThenStore(k *kit, n int, write, grow bool) *mb {
	return spawnThenStoreBy(k, n, write, grow, false)
}

// spawnThenStoreBy is spawnThenStore whose task's clause, when inferred,
// comes from its boundary summary (flowLib).
func spawnThenStoreBy(k *kit, n int, write, grow, inferred bool) *mb {
	k.lib()
	k.taskLib()
	ri := refI32(k)
	cell, feed := flowLib(k, inferred)
	rc := k.tab.Ref(cell)
	m := k.body(k.sig("SpawnThenStore", []types.Param{k.param("c", types.Bool)}, types.Void, types.EmptyErrors))
	for range n {
		v := m.user("v", types.I32, true)
		m.set(v, use(imm(types.I32, 1)))
		w := m.user("w", types.I32, true)
		m.set(w, use(imm(types.I32, 2)))
		cl := m.user("cell", cell, false)
		rw := m.temp(ri)
		m.set(rw, ref(m.local(w)))
		m.set(cl, m.agg(mir.AggStruct, k.known.Cell, cell, cp(m.local(rw))))
		m.end(rw)
		dst1 := m.user("dst1", ri, true)
		dst2 := m.user("dst2", ri, true)
		r1, r2 := m.temp(ri), m.temp(ri)
		m.set(r1, ref(m.local(w)))
		m.set(dst1, use(cp(m.local(r1))))
		m.set(r2, ref(m.local(w)))
		m.set(dst2, use(cp(m.local(r2))))
		m.end(r1, r2)
		s := m.openScope()
		cl2 := m.user("cell2", cell, false)
		rw2 := m.temp(ri)
		m.set(rw2, ref(m.local(w)))
		m.set(cl2, m.agg(mir.AggStruct, k.known.Cell, cell, cp(m.local(rw2))))
		m.end(rw2)
		rq := m.user("rq", rc, true)
		m.set(rq, ref(m.local(cl)))
		p1 := m.temp(k.tab.Mut(ri))
		m.set(p1, mutRef(m.local(dst1)))
		m.spawn(s, feed, argCopy(m.local(rq)), argMove(m.local(p1)))
		m.end(p1)
		put, spawn2, join := m.block(), m.block(), m.block()
		// The DFS visits spawn2 first, so put comes first in reverse
		// postorder.
		m.branch(cp(m.local(1)), spawn2, put)

		m.at(put)
		rv := m.temp(ri)
		m.set(rv, ref(m.local(v)))
		m.callv("Put", nil, argCopy(m.local(rq)), argCopy(m.local(rv)))
		m.end(rv)
		m.jump(join)

		m.at(spawn2)
		head, body := m.block(), m.block()
		if grow {
			m.jump(head)
			m.at(head)
			m.branch(cp(m.local(1)), body, join)
			m.at(body)
		}
		p2 := m.temp(k.tab.Mut(ri))
		m.set(p2, mutRef(m.local(dst2)))
		m.spawn(s, feed, argCopy(m.local(rq)), argMove(m.local(p2)))
		m.end(p2)
		if grow {
			m.set(rq, ref(m.local(cl2)))
			m.jump(head)
		} else {
			m.jump(join)
		}

		m.at(join)
		m.join(s)
		m.end(s, rq)
		if write {
			m.set(v, use(imm(types.I32, 3)))
		}
		m.callv("Use", []types.TypeID{types.I32}, argCopy(m.local(dst2)))
		m.callv("Use", []types.TypeID{types.I32}, argCopy(m.local(dst1)))
		m.end(dst2, dst1, cl2, cl, w, v)
	}
	m.ret(mir.ExitNormal)
	return m
}

// walkLib declares MakeArenaR (an arena holding its argument's loan by its
// making), PutR (`v into c`), Fill (`x into p` through `mut &Arena`),
// Arena.Free and FeedArena (`*q into p`, a task storing a cell's contents
// through `mut &Arena`); it returns Cell[&i32].
func walkLib(k *kit) types.TypeID {
	ri := refI32(k)
	cell := k.tab.Named(k.known.Cell, []types.GenericArg{types.TypeArg(ri)})
	rri := k.tab.Ref(cell)
	ra := k.tab.Ref(k.Arena)
	mk := k.fn("MakeArenaR", []types.Param{k.param("r", rri)}, k.Arena, types.EmptyErrors)
	mk.Flows.Sources = []types.Source{{Param: 1}}
	k.fn("PutR", []types.Param{k.param("c", ra), {Name: k.in.Intern("v"), Type: rri, Into: 1}}, types.Void, types.EmptyErrors)
	k.fn("Fill", []types.Param{k.param("p", k.tab.Mut(ra)), {Name: k.in.Intern("x"), Type: ri, Into: 1}}, types.Void, types.EmptyErrors)
	k.method("Arena", "Free", types.ByValue, k.Arena, nil, types.Void, types.EmptyErrors)
	feed := k.fn("FeedArena", []types.Param{k.param("q", rri), k.param("p", k.tab.Mut(ra))}, types.Void, types.EmptyErrors)
	feed.Flows.Stores = []types.Store{{From: 1, Into: 2}}
	k.fn("Put", []types.Param{k.param("c", rri), {Name: k.in.Intern("x"), Type: ri, Into: 1}}, types.Void, types.EmptyErrors)
	return cell
}

// arenaWalkThenStore is n arenas, each made from &y (y: Cell[&i32]), so it holds
// that loan by its making: per arena a branch whose first target, in
// reverse postorder, stores &short through `mut &a` (Fill, `x into p`), a
// writable walk that passes the arena into what was stored into its
// contents, and whose second puts &y into the arena (PutR). Only the first
// target's second run walks on to y, whose Cell takes the store, and stores
// &short there.
func arenaWalkThenStore(k *kit, n int) *mb {
	k.lib()
	ri := refI32(k)
	cell := walkLib(k)
	rri := k.tab.Ref(cell)
	ra := k.tab.Ref(k.Arena)
	m := k.body(k.sig("WalkThenStore", []types.Param{k.param("c", types.Bool)}, types.Void, types.EmptyErrors))
	for range n {
		z := m.user("z", types.I32, false)
		m.set(z, use(imm(types.I32, 1)))
		y := m.user("y", cell, false)
		rz := m.temp(ri)
		m.set(rz, ref(m.local(z)))
		m.set(y, m.agg(mir.AggStruct, k.known.Cell, cell, cp(m.local(rz))))
		m.end(rz)
		ry := m.user("ry", rri, false)
		m.set(ry, ref(m.local(y)))
		a := m.user("a", k.Arena, false)
		made := m.block()
		m.call(k.item("MakeArenaR"), nil, []mir.Arg{argCopy(m.local(ry))}, m.local(a), made)
		m.at(made)
		store, walk, join := m.block(), m.block(), m.block()
		m.branch(cp(m.local(1)), store, walk)

		m.at(walk)
		short := m.user("short", types.I32, false)
		m.set(short, use(imm(types.I32, 2)))
		rh := m.user("ra", ra, true)
		m.set(rh, ref(m.local(a)))
		pr := m.temp(k.tab.Mut(ra))
		m.set(pr, mutRef(m.local(rh)))
		ts := m.temp(ri)
		m.set(ts, ref(m.local(short)))
		m.callv("Fill", nil, argMove(m.local(pr)), argCopy(m.local(ts)))
		m.end(pr, ts, rh, short)
		m.jump(join)

		m.at(store)
		tp := m.temp(ra)
		m.set(tp, ref(m.local(a)))
		m.callv("PutR", nil, argCopy(m.local(tp)), argCopy(m.local(ry)))
		m.end(tp)
		m.jump(join)

		m.at(join)
		m.callv("Use", []types.TypeID{cell}, argCopy(m.local(ry)))
		m.callv("Arena.Free", nil, argMove(m.local(a)))
		m.end(a, ry, y, z)
	}
	m.ret(mir.ExitNormal)
	return m
}

// spawnWalkThenStore is n rounds of: an arena made from &y (y: Cell[&i32]
// holding &w), and a task spawned before a branch that stores what cell x
// holds through `mut &a` (FeedArena), whose walk the spawn caches. The
// branch's first target, in reverse postorder, puts &v into x, so the flow
// applies again there with the cached walk; its second puts &y into the
// arena, which makes the walk pass on to y. The spawn's own run again
// changes nothing (y holds &w already), so only the first target's second
// run, with a new walk, stores &v into y.
func spawnWalkThenStore(k *kit, n int) *mb {
	k.lib()
	k.taskLib()
	ri := refI32(k)
	cell := walkLib(k)
	rc := k.tab.Ref(cell)
	ra := k.tab.Ref(k.Arena)
	m := k.body(k.sig("SpawnWalkThenStore", []types.Param{k.param("c", types.Bool)}, types.Void, types.EmptyErrors))
	for range n {
		v := m.user("v", types.I32, false)
		m.set(v, use(imm(types.I32, 1)))
		w := m.user("w", types.I32, false)
		m.set(w, use(imm(types.I32, 2)))
		mkCell := func(name string) mir.LocalID {
			c := m.user(name, cell, false)
			rw := m.temp(ri)
			m.set(rw, ref(m.local(w)))
			m.set(c, m.agg(mir.AggStruct, k.known.Cell, cell, cp(m.local(rw))))
			m.end(rw)
			return c
		}
		x, y := mkCell("x"), mkCell("y")
		ry := m.user("ry", rc, false)
		m.set(ry, ref(m.local(y)))
		a := m.user("a", k.Arena, false)
		made := m.block()
		m.call(k.item("MakeArenaR"), nil, []mir.Arg{argCopy(m.local(ry))}, m.local(a), made)
		m.at(made)
		rh := m.user("ra", ra, true)
		m.set(rh, ref(m.local(a)))
		s := m.openScope()
		rq := m.user("rq", rc, false)
		m.set(rq, ref(m.local(x)))
		pr := m.temp(k.tab.Mut(ra))
		m.set(pr, mutRef(m.local(rh)))
		m.spawn(s, "FeedArena", argCopy(m.local(rq)), argMove(m.local(pr)))
		m.end(pr)
		store, put, join := m.block(), m.block(), m.block()
		m.branch(cp(m.local(1)), store, put)

		m.at(put)
		rv := m.temp(ri)
		m.set(rv, ref(m.local(v)))
		m.callv("Put", nil, argCopy(m.local(rq)), argCopy(m.local(rv)))
		m.end(rv)
		m.jump(join)

		m.at(store)
		tp := m.temp(ra)
		m.set(tp, ref(m.local(a)))
		m.callv("PutR", nil, argCopy(m.local(tp)), argCopy(m.local(ry)))
		m.end(tp)
		m.jump(join)

		m.at(join)
		m.join(s)
		m.end(s, rq, rh)
		m.callv("Arena.Free", nil, argMove(m.local(a)))
		m.end(a, ry, y, x, w, v)
	}
	m.ret(mir.ExitNormal)
	return m
}
