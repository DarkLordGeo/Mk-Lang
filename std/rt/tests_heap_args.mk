// Why: HeapAlloc and HeapResize take sizes and alignments from every
// allocator above them; an argument outside their contract must come back
// as a null block or a refused resize, never as a bogus pointer, a trap or
// a block that does not honour the alignment.
//
// What: the RT-HeapArgs- blocks: a negative new size for HeapResize on
// every kind of block, and alignments that are zero, negative, not a power
// of two, or past the heap's largest one, for HeapAlloc on every path, and
// AlignOk at every power of two and its neighbours.
//
// How: each block probes the small, large-span and huge paths and the
// dangling pointer of a zero-size request with the bad argument, and then
// checks that the same block or request with a valid argument still works.

import std.raw

// HaNull reports whether HeapAlloc(size, align) is null.
HaNull(size: int, align: int): bool {
    return raw.IsNull(HeapAlloc(size, align))
}

test "RT-HeapArgs-ResizeNegative a negative new size is refused for small, span, huge and dangling blocks" {
    for new in [-1, -16, -PageBytes, -(1 << 62)] {
        p := HeapAlloc(20, 8)
        Assert(!HeapResize(p, 20, new, 8))
        Assert(HeapUsable(p, 8) == 32)
        HeapFree(p, 20, 8)
        q := HeapAlloc(9000, 8)
        Assert(!HeapResize(q, 9000, new, 8))
        Assert(HeapUsable(q, 8) == PageBytes)
        HeapFree(q, 9000, 8)
        n := (3 << 20) + 100
        h := HeapAlloc(n, 8)
        c := HeapUsable(h, 8)
        Assert(!HeapResize(h, n, new, 8))
        Assert(HeapUsable(h, 8) == c)
        HeapFree(h, n, 8)
        for align in [8192, SegBytes, 8 << 20] {
            g := HeapAlloc(100, align)
            Assert(Real(g))
            Assert(!HeapResize(g, 100, new, align))
            HeapFree(g, 100, align)
        }
        d := HeapAlloc(0, 8)
        Assert(!Real(d))
        Assert(!HeapResize(d, 0, new, 8))
    }
    // Zero and the block's own bound stay granted.
    p := HeapAlloc(20, 8)
    Assert(HeapResize(p, 20, 0, 8))
    Assert(HeapResize(p, 0, 32, 8))
    HeapFree(p, 32, 8)
    d := HeapAlloc(0, 8)
    Assert(HeapResize(d, 0, 0, 8))
}

test "RT-HeapArgs-AlignInvalid an alignment that is not a power of two, or past the largest, is a null block on every path" {
    // Not a power of two: below 16 (the magazine path), up to 4 KiB (the
    // class step), past 4 KiB (the huge path), with a large and a huge size.
    for align in [3, 6, 12, 24, 48, 96, 1000, 4095, 4097, 6000, 12288, (1 << 20) + PageBytes] {
        for size in [0, 1, 16, 100, SmallMax, SmallMax + 1, LargeMax + 1] {
            Assert(HaNull(size, align))
        }
    }
    // Powers of two past the largest alignment the heap serves.
    for align in [1 << 31, 1 << 40, 1 << 62] {
        for size in [0, 1, 100, LargeMax + 1] {
            Assert(HaNull(size, align))
        }
    }
    // Every valid power of two up to 8 MiB still serves an aligned block.
    var a := 1
    for a <= 8 << 20 {
        for size in [1, 100, SmallMax + 1] {
            p := HeapAlloc(size, a)
            Assert(Real(p) && raw.Addr(p) % Trunc[uint](a) == 0)
            HeapFree(p, size, a)
        }
        a *= 2
    }
}

test "RT-HeapArgs-AlignOk every power of two from 1 to MaxAlign passes, its neighbours and the rest of int do not" {
    var a := 1
    for a <= MaxAlign {
        Assert(AlignOk(a))
        Assert(a <= 2 || !AlignOk(a - 1))
        Assert(a == 1 || !AlignOk(a + 1))
        Assert(!AlignOk(-a))
        a *= 2
    }
    Assert(!AlignOk(MaxAlign * 2))
    Assert(!AlignOk(MaxAlign + 1))
    Assert(!AlignOk(0))
    for sh in 31..63 {
        Assert(!AlignOk(1 << sh))
    }
    Assert(!AlignOk(0 - (1 << 62) - (1 << 62)))
    // HeapAlloc's dangling pointer of a zero-size request takes the same
    // test: every valid align below 4 MiB is its own address.
    var d := 1
    for d < SegBytes {
        Assert(raw.Addr(HeapAlloc(0, d)) == Trunc[uint](d))
        d *= 2
    }
}

test "RT-HeapArgs-AlignZeroNegative a zero or negative alignment is a null block, never a trap or a dangling pointer" {
    // The minimum int is a negative power of two in two's complement.
    for align in [-8, -4096, -(1 << 62), 0 - (1 << 62) - (1 << 62)] {
        for size in [0, 1, 16, 100, SmallMax, SmallMax + 1, LargeMax + 1] {
            Assert(HaNull(size, align))
        }
    }
    for size in [0, 1, 16, 100, SmallMax, SmallMax + 1, LargeMax + 1] {
        Assert(HaNull(size, 0))
    }
}
