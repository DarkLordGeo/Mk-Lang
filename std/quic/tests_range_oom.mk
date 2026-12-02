// Why: the acknowledged and lost byte-range lists of STREAM and CRYPTO send
// state grow while ACK frames from the peer are processed, so an allocation
// failure there must be an error the connection can act on, never a panic,
// and must leave each list as it was.
//
// What: tests that split and merge ranges under mem.Failing, and sweep every
// allocation of a send, ack, loss and retransmit cycle on Streams and on
// CryptoStreams.
//
// How: each sweep runs the cycle once per request number with that request
// failing, until a run meets no failure.

import std.mem

// A copy of up to 32 ranges of list, and its length.
TRoSnap(list: &HeapList[ByteRange]): (rs: [32]ByteRange, n: int) {
    var rs: [32]ByteRange = [ByteRange(lo: 0, hi: 0); 32]
    for i in 0..list.Len() {
        rs[i] = list[i]
    }
    return (rs: rs, n: list.Len())
}

// Reports whether list holds exactly the ranges of snap.
TRoSame(list: &HeapList[ByteRange], snap: &(rs: [32]ByteRange, n: int)): bool {
    if list.Len() != snap.n {
        return false
    }
    for i in 0..snap.n {
        if list[i].lo != snap.rs[i].lo || list[i].hi != snap.rs[i].hi {
            return false
        }
    }
    return true
}

test "a range split or insert that cannot allocate leaves the range list unchanged" (sys: &System) {
    var hits := 0
    for k in 1..20 {
        for at in 0..8 {
            f := mem.Failing.New(sys.heap.Alloc(), at)
            a := f.Alloc()
            var list := HeapList[ByteRange].New(a)
            defer list.Free(a)
            var setup_ok := true
            for i in 0..k {
                lo := Cast[u64](i * 10)
                MergeRange(a, mut list, lo, lo + 5) else {
                    setup_ok = false
                }
            }
            if setup_ok && list.Len() == k {
                snap := TRoSnap(&list)
                x := Cast[u64]((k - 1) * 10)
                // Removing the middle of the last range splits it in two.
                var failed := false
                SubtractRange(a, mut list, x + 1, x + 3) else {
                    failed = true
                }
                if failed {
                    hits += 1
                    Assert(TRoSame(&list, &snap))
                } else {
                    Assert(list.Len() == k + 1)
                    Assert(list[k - 1].lo == x && list[k - 1].hi == x + 1)
                    Assert(list[k].lo == x + 3 && list[k].hi == x + 5)
                }
                // A new disjoint range past the end is an insert.
                snap2 := TRoSnap(&list)
                var failed2 := false
                MergeRange(a, mut list, 1000, 1010) else {
                    failed2 = true
                }
                if failed2 {
                    hits += 1
                    Assert(TRoSame(&list, &snap2))
                } else {
                    Assert(list[list.Len() - 1].lo == 1000)
                }
            }
        }
    }
    Assert(hits > 0)
}

// The byte at offset off of the test payload.
TRoPat(off: int): u8 {
    return Cast[u8]((off * 13 + 5) % 253)
}

// Runs one send, ack-odd, lose-even, retransmit, ack-all cycle of a 3,000-byte
// stream on a.
TRoStreamCycle(a: &Alloc) {
    lim := T3PeerLimits()
    var cli := Streams.New(a, true, &lim) else { return }
    defer cli.Free(a)
    opened := cli.Open(a, false) else { return }
    id := opened.Must()
    var data: [3000]u8 = [0; 3000]
    for i in 0..3000 {
        data[i] = TRoPat(i)
    }
    _ = cli.Write(a, id, data[..], true) else { return }
    var fs: [64]SentFrame = [T3DummyFrame(); 64]
    var nf := 0
    for nf < 60 {
        var out: [128]u8 = [0; 128]
        r := cli.Next(a, mut out[..], 128, mut fs[nf..])
        if r.frames == 0 {
            break
        }
        nf += r.frames
    }
    Assert(nf > 10)
    // Acknowledge every odd frame, then lose every even frame but the first.
    for i in 0..nf {
        if i % 2 == 1 {
            cli.OnAcked(a, &fs[i])
        }
    }
    for i in 2..nf {
        if i % 2 == 0 {
            cli.OnLost(a, &fs[i])
        }
    }
    cli.OnAcked(a, &fs[0])
    // Retransmit what was lost and acknowledge it.
    for _ in 0..40 {
        var out: [128]u8 = [0; 128]
        var rf: [4]SentFrame = [T3DummyFrame(); 4]
        r := cli.Next(a, mut out[..], 128, mut rf[..])
        if r.frames == 0 {
            break
        }
        for j in 0..r.frames {
            cli.OnAcked(a, &rf[j])
        }
    }
}

// The same cycle on the Initial CRYPTO stream.
TRoCryptoCycle(a: &Alloc) {
    var cs := CryptoStreams.New(a)
    defer cs.Free(a)
    var data: [3000]u8 = [0; 3000]
    for i in 0..3000 {
        data[i] = TRoPat(i)
    }
    cs.Queue(a, Space.Initial, data[..]) else { return }
    var fs: [64]SentFrame = [T3DummyFrame(); 64]
    var nf := 0
    for nf < 60 {
        var out: [128]u8 = [0; 128]
        r := cs.Next(Space.Initial, mut out[..], 128, mut fs[nf..])
        if r.frames == 0 {
            break
        }
        nf += r.frames
    }
    Assert(nf > 10)
    for i in 0..nf {
        if i % 2 == 1 {
            cs.OnAcked(a, &fs[i])
        }
    }
    for i in 2..nf {
        if i % 2 == 0 {
            cs.OnLost(a, &fs[i])
        }
    }
    cs.OnAcked(a, &fs[0])
    for _ in 0..40 {
        var out: [128]u8 = [0; 128]
        var rf: [4]SentFrame = [T3DummyFrame(); 4]
        r := cs.Next(Space.Initial, mut out[..], 128, mut rf[..])
        if r.frames == 0 {
            break
        }
        for j in 0..r.frames {
            cs.OnAcked(a, &rf[j])
        }
    }
}

// Runs the cycle of kind (0 STREAM, 1 CRYPTO) with request number at failing.
// Returns the requests that failed and the bytes left allocated afterwards.
TRoRun(sys: &System, kind: int, at: int): (failed: int, live: int) {
    lim := mem.Limit.New(sys.heap.Alloc(), 1 << 20)
    f := mem.Failing.New(lim.Alloc(), at)
    if kind == 0 {
        TRoStreamCycle(f.Alloc())
    } else {
        TRoCryptoCycle(f.Alloc())
    }
    return (failed: f.Failed(), live: lim.Bytes())
}

test "every allocation failure while STREAM data is acked, lost and resent is survived" (sys: &System) {
    var at := 0
    for {
        r := TRoRun(sys, 0, at)
        Assert(r.live == 0)
        if r.failed == 0 {
            break
        }
        at += 1
    }
    Assert(at > 3)
}

test "every allocation failure while CRYPTO data is acked, lost and resent is survived" (sys: &System) {
    var at := 0
    for {
        r := TRoRun(sys, 1, at)
        Assert(r.live == 0)
        if r.failed == 0 {
            break
        }
        at += 1
    }
    Assert(at > 3)
}
