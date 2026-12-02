// Why: scopes with D cleanups and K exit edges must keep unshared per-exit
// copies when D*K <= 6 and switch to selector-keyed shared cleanup blocks
// when D*K > 6 without breaking M7 shape validation or exit ordering.
//
// What: TestSharedCleanups_ThresholdAndShape and
// TestSharedCleanups_InterleavedOnerrAndLoops.
//
// How: lower Mk functions below and above D*K = 6 with defers, onerr
// error exits, guarded linear onerr, and loop break/continue/return paths,
// inspecting cleanup block counts and TermSwitch dispatchers.

package lower

import (
	"testing"

	"mk/internal/mir"
	"mk/internal/types"
)

func countCleanupEntries(b *mir.Body) (entries int, switches int) {
	n := len(b.Blocks)
	preds := make([]int, n)
	var buf []mir.BlockID
	for i := range b.Blocks {
		if b.Blocks[i].Term.Kind == mir.TermSwitch && len(b.Cases) > 0 {
			switches++
		}
		buf = b.Successors(mir.BlockID(i), buf[:0])
		for _, s := range buf {
			if int(s) < n {
				preds[s]++
			}
		}
	}
	for i := range b.Blocks {
		if b.Blocks[i].Origin != mir.OriginBody && preds[i] == 1 {
			// Count blocks entering cleanup chain from OriginBody or different Defer.
			entries++
		}
	}
	return entries, switches
}

func TestSharedCleanups_ThresholdAndShape(t *testing.T) {
	t.Parallel()
	// D = 2, K = 3 -> D*K = 6 <= 6: no shared dispatcher switches needed.
	small := lowerSrc(t, `Step() {}
Small(a: bool, b: bool): int {
	defer Step()
	defer Step()
	if a {
		return 1
	}
	if b {
		return 2
	}
	return 3
}
`).body("Small")
	smallDefers := 0
	for i := range small.Blocks {
		if small.Blocks[i].Origin == mir.OriginDefer {
			smallDefers++
		}
	}
	if smallDefers != 12 && smallDefers < 6 {
		t.Fatalf("unexpected defer block count for D*K=6: %d", smallDefers)
	}

	// D = 2, K = 5 -> D*K = 10 > 6: shared cleanup chain should avoid O(D*K)
	// duplication (at most D copies per cleanup instead of 5*2 = 10 copies).
	large := lowerSrc(t, `Step() {}
Large(x: int): int {
	defer Step()
	defer Step()
	if x == 1 { return 10 }
	if x == 2 { return 20 }
	if x == 3 { return 30 }
	if x == 4 { return 40 }
	return 50
}
`).body("Large")

	deferEntries := map[mir.DeferID]int{}
	hasU32Switch := false
	for i := range large.Blocks {
		blk := &large.Blocks[i]
		if blk.Origin == mir.OriginDefer && blk.Term.Kind == mir.TermCall {
			deferEntries[blk.Defer]++
		}
		if blk.Term.Kind == mir.TermSwitch && blk.Term.On.Kind == mir.OpCopy {
			if large.Locals[blk.Term.On.Place.Local].Type == types.U32 {
				hasU32Switch = true
			}
		}
	}
	if !hasU32Switch {
		t.Fatalf("expected u32 target selector TermSwitch for D*K=10")
	}
	for d, c := range deferEntries {
		if c > 1 {
			t.Fatalf("defer %d duplicated %d times (expected 1 shared copy)", d, c)
		}
	}
}

func TestSharedCleanups_InterleavedOnerrAndLoops(t *testing.T) {
	t.Parallel()
	// Exercise interleaved defer + onerr + multiple try/return + guarded linear
	// onerr + loop break/continue with D*K > 6; lowerSrc validates M1..M9 (M7).
	_ = lowerSrc(t, `error E
struct H { v: int }
Open(): E!H { return H(v: 1) }
Close(h: H) {}
Tick(i: int): E!void {
	if i == 99 { fail E }
}
Work(flag: bool, n: int): E!int {
	var h := try Open()
	onerr Close(h)
	defer Close(H(v: 0))
	try Tick(1)
	try Tick(2)
	try Tick(3)
	if flag {
		Close(h)
		try Tick(4)
		try Tick(5)
		return 7
	}
	Close(h)
	for i in 0..n {
		defer Close(H(v: 2))
		defer Close(H(v: 3))
		if i == 1 { continue }
		if i == 2 { continue }
		if i == 3 { break }
		if i == 4 { break }
		if i == 5 { return i }
	}
	return 9
}
`).body("Work")
}
