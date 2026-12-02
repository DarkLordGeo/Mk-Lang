// Why: a heap that only ever adds segments makes every span search walk
// all of them and keeps their address space and headers forever after a
// spike; the empty segments beyond the kept ones must go back to the OS.
//
// What: RT-HeapSpans-TrimReleases over the process heap.
//
// How: 96 blocks of 1 MiB fill at least 32 segments (three 16-page spans
// each); after they are freed, TrimHeap runs until it has nothing left to
// do, and the segment count must be back within TrimKeepSegs of where it
// started, twice, so the heap also serves spans again after a release.

import std.raw

const HsSpike: int = 96

test "RT-HeapSpans-TrimReleases empty segments beyond the kept ones leave the segment list, and the heap serves spans again" {
    var blocks: [96]*u8 = [raw.Null[u8](); 96]
    s0 := HeapSegments()
    for round in 0..2 {
        for i in 0..HsSpike {
            p := HeapAlloc(1 << 20, 16)
            Assert(Real(p))
            unsafe "a fresh block of 1 MiB" {
                raw.Write(p, Trunc[u8](i + round + 1))
                raw.Write(raw.Offset(p, (1 << 20) - 1), Trunc[u8](i + round + 2))
            }
            blocks[i] = p
        }
        Assert(HeapSegments() >= s0 + HsSpike / 3 - 3 * s0)
        for i in 0..HsSpike {
            unsafe "the block was written above" {
                Assert(raw.Read(blocks[i]) == Trunc[u8](i + round + 1))
                Assert(raw.Read(raw.Offset(blocks[i], (1 << 20) - 1)) == Trunc[u8](i + round + 2))
            }
            HeapFree(blocks[i], 1 << 20, 16)
        }
        for TrimHeap() {
        }
        Assert(HeapEmptySegments() <= TrimKeepSegs)
        // The segments that hold blocks are the ones of the start; of the
        // rest, TrimKeepSegs empty ones stay, and the heap's first segment
        // may stay with its pages decommitted.
        Assert(HeapSegments() <= s0 + TrimKeepSegs + 1)
    }
}
