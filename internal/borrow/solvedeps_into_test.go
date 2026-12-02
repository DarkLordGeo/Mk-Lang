// Why: an `x into p` clause and an inferred callee's boundary Writes are
// task flows recorded by their own code paths (the into targets of
// noteTaskFlows, noteBoundaryTaskFlows), each of which must mark stale the
// blocks that applied a flow it grew; a body must exercise each path.
// What: boundaryWrite (a boundary summary of one write), intoLib,
// spawnIntoThenStore (an `x into p` clause, declared or inferred, grown
// after a store applied it) and TestSolveShapeClauses, which checks that
// each solve shape records the flows of the kind its name says.
// How: the shape spawns, in a loop on one branch, a task storing rx into
// dst and points rx at a second local after the spawn; the other branch,
// first in reverse postorder, stores into dst, which applies that task's
// flow (a first task, spawned before the branch, keeps it open there); only
// its run after the loop's second run applies the grown clause.
package borrow

import (
	"strings"
	"testing"

	"mk/internal/mir"
	"mk/internal/types"
)

// boundaryWrite is the boundary summary of a function of params parameters
// whose only write stores into parameter into's referent H(from) when
// held, else B(from, *).
func boundaryWrite(params uint32, into, from types.ParamIndex, held bool) *types.BoundarySummary {
	bs := &types.BoundarySummary{NumParams: params}
	id := bs.BehindAnyOrigin(from)
	if held {
		id = bs.HeldOrigin(from)
	}
	var o types.OriginPair
	o.Shared.Set(id)
	bs.Writes = []types.WriteDest{{Param: into, OriginPair: o}}
	return bs
}

// intoLib declares SetRef(p: mut &i32, x: &i32 into p) and the task that
// stores its x, Keep(x: &i32 into p, p: mut &i32), and returns the task's
// name; when inferred, KeepInferred declares no clause and stores H(x) into
// p by its boundary summary's Writes.
func intoLib(k *kit, inferred bool) string {
	ri := refI32(k)
	k.fn("SetRef", []types.Param{k.param("p", k.tab.Mut(ri)), {Name: k.in.Intern("x"), Type: ri, Into: 1}}, types.Void, types.EmptyErrors)
	if inferred {
		keep := k.fn("KeepInferred", []types.Param{k.param("x", ri), k.param("p", k.tab.Mut(ri))}, types.Void, types.EmptyErrors)
		keep.Boundary = boundaryWrite(2, 2, 1, true)
		return "KeepInferred"
	}
	k.fn("Keep", []types.Param{{Name: k.in.Intern("x"), Type: ri, Into: 2}, k.param("p", k.tab.Mut(ri))}, types.Void, types.EmptyErrors)
	return "Keep"
}

// spawnIntoThenStore is n rounds of: dst1 := &w, dst := &w, a scope, rx :=
// &v1 and a first task storing rx into dst1, which makes the scope hold &v1
// on every path, then a branch. Its first target in reverse postorder
// stores &w into dst (SetRef), which applies there the flow of the second
// task (open: the scope holds its q's &v1), and goes on through a block of
// its own to the join; its second is a loop that spawns the second task,
// storing rx into dst, and then points rx at v2, so that clause's q grows
// on the loop's second run, after the first target applied it with &v1
// only. With write, v2 is written after the join while dst is still used.
func spawnIntoThenStore(k *kit, n int, write, inferred bool) *mb {
	k.lib()
	k.taskLib()
	ri := refI32(k)
	keep := intoLib(k, inferred)
	m := k.body(k.sig("SpawnIntoThenStore", []types.Param{k.param("c", types.Bool)}, types.Void, types.EmptyErrors))
	for range n {
		v1 := m.user("v1", types.I32, false)
		m.set(v1, use(imm(types.I32, 1)))
		v2 := m.user("v2", types.I32, true)
		m.set(v2, use(imm(types.I32, 2)))
		w := m.user("w", types.I32, false)
		m.set(w, use(imm(types.I32, 3)))
		dst1 := m.user("dst1", ri, true)
		dst := m.user("dst", ri, true)
		r1, r := m.temp(ri), m.temp(ri)
		m.set(r1, ref(m.local(w)))
		m.set(dst1, use(cp(m.local(r1))))
		m.set(r, ref(m.local(w)))
		m.set(dst, use(cp(m.local(r))))
		m.end(r1, r)
		s := m.openScope()
		rx := m.user("rx", ri, true)
		m.set(rx, ref(m.local(v1)))
		p1 := m.temp(k.tab.Mut(ri))
		m.set(p1, mutRef(m.local(dst1)))
		m.spawn(s, keep, argCopy(m.local(rx)), argMove(m.local(p1)))
		m.end(p1)
		store, after, loop, head, body, join := m.block(), m.block(), m.block(), m.block(), m.block(), m.block()
		// The DFS visits loop first, so store comes first in reverse
		// postorder.
		m.branch(cp(m.local(1)), loop, store)

		m.at(store)
		pd := m.temp(k.tab.Mut(ri))
		m.set(pd, mutRef(m.local(dst)))
		rw := m.temp(ri)
		m.set(rw, ref(m.local(w)))
		m.callv("SetRef", nil, argMove(m.local(pd)), argCopy(m.local(rw)))
		m.end(pd, rw)
		m.jump(after)

		m.at(after)
		m.callv("Use", []types.TypeID{types.I32}, argCopy(m.local(dst)))
		m.jump(join)

		m.at(loop)
		m.jump(head)
		m.at(head)
		m.branch(cp(m.local(1)), body, join)
		m.at(body)
		p := m.temp(k.tab.Mut(ri))
		m.set(p, mutRef(m.local(dst)))
		m.spawn(s, keep, argCopy(m.local(rx)), argMove(m.local(p)))
		m.end(p)
		m.set(rx, ref(m.local(v2)))
		m.jump(head)

		m.at(join)
		m.join(s)
		m.end(s, rx)
		if write {
			m.set(v2, use(imm(types.I32, 4)))
		}
		m.callv("Use", []types.TypeID{types.I32}, argCopy(m.local(dst)))
		m.callv("Use", []types.TypeID{types.I32}, argCopy(m.local(dst1)))
		m.end(dst, dst1, w, v2, v1)
	}
	m.ret(mir.ExitNormal)
	return m
}

// TestSolveShapeClauses: each flow shape records task flows of the kind its
// name says, in both environments: an inferred shape only through the
// callee's boundary Writes (boundaryFlowAt), a declared one only through
// its clauses (taskFlowAt), and an into shape only direct `x into p` flows,
// any other only `*q into p` ones.
func TestSolveShapeClauses(t *testing.T) {
	t.Parallel()
	n := 0
	for _, sh := range solveShapes {
		if !strings.Contains(sh.name, "flow") {
			continue
		}
		n++
		inferred, into := strings.HasPrefix(sh.name, "inferred"), strings.Contains(sh.name, "into")
		t.Run(sh.name, func(t *testing.T) {
			k := newKit(t)
			m := sh.build(k)
			m.validate(t)
			for i, env := range solveEnvs(m) {
				c := newChecker(m.b, env())
				c.run()
				if len(c.taskFlows) == 0 {
					t.Fatalf("env %d: no task flow recorded", i)
				}
				if got := len(c.boundaryFlowAt) != 0; got != inferred || (len(c.taskFlowAt) != 0) == inferred {
					t.Fatalf("env %d: %d flows from boundary Writes, %d from clauses; inferred=%v", i, len(c.boundaryFlowAt), len(c.taskFlowAt), inferred)
				}
				for j, f := range c.taskFlows {
					if f.direct != into {
						t.Fatalf("env %d: flow %d direct=%v, want %v", i, j, f.direct, into)
					}
				}
			}
		})
	}
	if n != 12 {
		t.Fatalf("%d flow shapes, want 12", n)
	}
}
