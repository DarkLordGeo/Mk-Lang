// Why: solve's transfers read two body-wide tables that grow while it runs,
// allocStored and the task flows; a growth must run again the blocks whose
// transfer read what grew, and only those: running every reached block on
// each growth makes a body with many allocator stores cost blocks times
// growths.
//
// What: solveDeps (who read what during solve), the solve modes, the read
// hooks (readAlloc, readFlowAt, readFlow, readFlowWalk), the change hooks
// (grewAlloc, grewFlowAt, grewFlow), and rerun, which decides at the end of
// a round which reached blocks run again.
//
// How: while solve transfers block b, every read of allocStored[t], of the
// flow index flowAt[t], of a flow's clause or of a flow walk records b as a
// reader of it. A change to one of them marks its readers stale; a block's
// run clears its own mark first, so a change it makes after its reads marks
// it again. The trigger is unchanged: only when allocStored or the flows
// grew in a round do blocks run again, and then exactly the stale ones, in
// reverse postorder rounds as before. A block that is not stale read nothing
// that changed since its last run from the same entry, so it would give the
// same out-states. A flow walk taken from its cache reads no allocStored
// entry, so a block that used a flow walk is stale after any growth of
// allocStored.

package borrow

import "mk/internal/mir"

// solveMode picks which reached blocks run again after a round in which
// allocStored or the flows grew.
type solveMode uint8

const (
	// solveStale runs the blocks that read what changed (the checker's mode).
	solveStale solveMode = iota
	// solveAll runs every reached block: the reference of the tests.
	solveAll
	// solveNone runs none: tests use it to show that a body depends on the
	// runs again.
	solveNone
)

// solveDeps records, during solve, the blocks that read each growing table.
type solveDeps struct {
	// on is set while solve transfers cur.
	on  bool
	cur mir.BlockID
	// alloc and flowAt are the readers of allocStored[t] and flowAt[t];
	// flow the readers of flow j's clause; walk the blocks that used a flow
	// walk. seen dedupes the records.
	alloc  map[rootID][]mir.BlockID
	flowAt map[rootID][]mir.BlockID
	flow   map[int][]mir.BlockID
	walk   []mir.BlockID
	seen   map[depKey]struct{}
	// stale marks the blocks to run again at the next growth.
	stale []bool
	// grew counts the changes that marked some block stale; reruns the
	// blocks run again (tests read both).
	grew, reruns int
}

// depKey is one (table, key, block) reader record.
type depKey struct {
	table uint8
	key   uint32
	b     mir.BlockID
}

const (
	depAlloc uint8 = iota
	depFlowAt
	depFlow
	depWalk
)

func newSolveDeps(blocks int) *solveDeps {
	return &solveDeps{alloc: map[rootID][]mir.BlockID{}, flowAt: map[rootID][]mir.BlockID{},
		flow: map[int][]mir.BlockID{}, seen: map[depKey]struct{}{}, stale: make([]bool, blocks)}
}

// begin starts block b's run: what it reads from here on is recorded, and
// its stale mark is cleared.
func (d *solveDeps) begin(b mir.BlockID) {
	d.on, d.cur = true, b
	d.stale[b] = false
}

// note records the current block as a reader of (table, key); it reports
// whether the record is new.
func (d *solveDeps) note(table uint8, key uint32) bool {
	k := depKey{table, key, d.cur}
	if _, ok := d.seen[k]; ok {
		return false
	}
	d.seen[k] = struct{}{}
	return true
}

// mark makes every block of bs stale.
func (d *solveDeps) mark(bs []mir.BlockID) {
	if len(bs) != 0 {
		d.grew++
	}
	for _, b := range bs {
		d.stale[b] = true
	}
}

// recording reports whether reads are recorded now: during solve's
// transfers, not during the report pass.
func (c *checker) recording() bool { return c.deps != nil && c.deps.on && !c.report }

// readAlloc records a read of allocStored[t].
func (c *checker) readAlloc(t rootID) {
	if c.recording() && c.deps.note(depAlloc, uint32(t)) {
		c.deps.alloc[t] = append(c.deps.alloc[t], c.deps.cur)
	}
}

// readFlowAt records a read of the flow index at root t: every store into t
// reads it (storeInto), and closeFlows reads it only at a root it stored
// into.
func (c *checker) readFlowAt(t rootID) {
	if c.recording() && c.deps.note(depFlowAt, uint32(t)) {
		c.deps.flowAt[t] = append(c.deps.flowAt[t], c.deps.cur)
	}
}

// readFlow records a read of flow j's clause.
func (c *checker) readFlow(j int) {
	if c.recording() && c.deps.note(depFlow, uint32(j)) {
		c.deps.flow[j] = append(c.deps.flow[j], c.deps.cur)
	}
}

// readFlowWalk records the use of a flow walk, which may come from its
// cache and then reads no allocStored entry.
func (c *checker) readFlowWalk() {
	if c.recording() && c.deps.note(depWalk, 0) {
		c.deps.walk = append(c.deps.walk, c.deps.cur)
	}
}

// grewAlloc marks the readers of allocStored[t], and the users of flow
// walks, stale.
func (c *checker) grewAlloc(t rootID) {
	if c.deps != nil {
		c.deps.mark(c.deps.alloc[t])
		c.deps.mark(c.deps.walk)
	}
}

// grewFlowAt marks the readers of the flow index at root r stale.
func (c *checker) grewFlowAt(r rootID) {
	if c.deps != nil {
		c.deps.mark(c.deps.flowAt[r])
	}
}

// grewFlow marks the readers of flow j's clause stale.
func (c *checker) grewFlow(j int) {
	if c.deps != nil {
		c.deps.mark(c.deps.flow[j])
	}
}

// rerun reports whether reached block b runs again after a round in which
// allocStored or the flows grew, and clears its stale mark.
func (c *checker) rerun(b mir.BlockID) bool {
	switch c.solveMode {
	case solveAll:
		return true
	case solveNone:
		return false
	}
	if !c.deps.stale[b] {
		return false
	}
	c.deps.stale[b] = false
	c.deps.reruns++
	return true
}
