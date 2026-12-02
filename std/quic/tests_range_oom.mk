// Why: the acknowledged and lost byte-range lists of STREAM and CRYPTO send
// state grow while ACK frames from the peer are processed, so an allocation
// failure there must be an error the connection acts on, never a panic, and
// must leave each list as it was.
//
// What: tests that split, merge and clip ranges under mem.Failing, sweep every
// allocation of a send, ack, loss and retransmit cycle on Streams and on
// CryptoStreams, and check that the connection fails with INTERNAL_ERROR on a
// range that could not be recorded.
//
// How: each sweep runs the cycle once per request number with that request
// failing, until a run meets no failure, and keeps driving the cycle after the
// failure so a broken invariant shows as a panic in Next.

import std.mem
import std.sim
import std.time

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

test "DropBelow removes and trims the ranges below a base" (sys: &System) {
    // (base, ranges kept, lo of the first kept range)
    cases: [6](base: u64, n: int, lo: u64) = [
        (base: 0, n: 3, lo: 10),
        (base: 10, n: 3, lo: 10),
        (base: 15, n: 3, lo: 15),
        (base: 20, n: 2, lo: 30),
        (base: 45, n: 1, lo: 50),
        (base: 100, n: 0, lo: 0),
    ]
    h := sys.heap.Alloc()
    for c in cases {
        var list := HeapList[ByteRange].New(h)
        defer list.Free(h)
        try MergeRange(h, mut list, 10, 20)
        try MergeRange(h, mut list, 30, 40)
        try MergeRange(h, mut list, 50, 60)
        DropBelow(mut list, c.base)
        Assert(list.Len() == c.n)
        if c.n > 0 {
            Assert(list[0].lo == c.lo)
            Assert(list[list.Len() - 1].hi == 60)
        }
    }
}

// The byte at offset off of the test payload.
TRoPat(off: int): u8 {
    return Cast[u8]((off * 13 + 5) % 253)
}

// Runs one send, ack-odd, lose-even, retransmit, ack-all cycle of a 3,000-byte
// stream on a. Reports whether setup finished, whether a range could not be
// recorded, and whether the peer ended up acknowledging every byte and FIN.
TRoStreamCycle(a: &Alloc): (ran: bool, oom: bool, complete: bool) {
    lim := T3PeerLimits()
    var cli := Streams.New(a, true, &lim) else { return (ran: false, oom: false, complete: false) }
    defer cli.Free(a)
    opened := cli.Open(a, false) else { return (ran: false, oom: false, complete: false) }
    id := opened.Must()
    var data: [3000]u8 = [0; 3000]
    for i in 0..3000 {
        data[i] = TRoPat(i)
    }
    _ = cli.Write(a, id, data[..], true) else { return (ran: false, oom: false, complete: false) }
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
    var oom := false
    // Acknowledge every odd frame, then lose every even frame but the first.
    for i in 0..nf {
        if i % 2 == 1 {
            cli.OnAcked(a, &fs[i])
            if cli.TakeRangeOom() {
                oom = true
            }
        }
    }
    for i in 2..nf {
        if i % 2 == 0 {
            cli.OnLost(a, &fs[i])
            if cli.TakeRangeOom() {
                oom = true
            }
        }
    }
    cli.OnAcked(a, &fs[0])
    if cli.TakeRangeOom() {
        oom = true
    }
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
            if cli.TakeRangeOom() {
                oom = true
            }
        }
    }
    complete := match cli.map.Get(&id) {
        some(entry) { entry.send.state == SendState.DataRecvd }
        none { false }
    }
    return (ran: true, oom: oom, complete: complete)
}

// The same cycle on the Initial CRYPTO stream.
TRoCryptoCycle(a: &Alloc): (ran: bool, oom: bool, complete: bool) {
    var cs := CryptoStreams.New(a)
    defer cs.Free(a)
    var data: [3000]u8 = [0; 3000]
    for i in 0..3000 {
        data[i] = TRoPat(i)
    }
    cs.Queue(a, Space.Initial, data[..]) else { return (ran: false, oom: false, complete: false) }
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
    var oom := false
    for i in 0..nf {
        if i % 2 == 1 {
            cs.OnAcked(a, &fs[i])
            if cs.TakeRangeOom() {
                oom = true
            }
        }
    }
    for i in 2..nf {
        if i % 2 == 0 {
            cs.OnLost(a, &fs[i])
            if cs.TakeRangeOom() {
                oom = true
            }
        }
    }
    cs.OnAcked(a, &fs[0])
    if cs.TakeRangeOom() {
        oom = true
    }
    for _ in 0..40 {
        var out: [128]u8 = [0; 128]
        var rf: [4]SentFrame = [T3DummyFrame(); 4]
        r := cs.Next(Space.Initial, mut out[..], 128, mut rf[..])
        if r.frames == 0 {
            break
        }
        for j in 0..r.frames {
            cs.OnAcked(a, &rf[j])
            if cs.TakeRangeOom() {
                oom = true
            }
        }
    }
    li := SpaceIndex(Space.Initial)
    complete := !cs.HasPending(Space.Initial) && cs.levels[li].tx_base == cs.levels[li].tx_write
    return (ran: true, oom: oom, complete: complete)
}

// Runs the cycle of kind (0 STREAM, 1 CRYPTO) with request number at failing.
// Returns the cycle's report, the requests that failed and the bytes left
// allocated afterwards.
TRoRun(sys: &System, kind: int, at: int): (ran: bool, oom: bool, complete: bool, failed: int, live: int) {
    lim := mem.Limit.New(sys.heap.Alloc(), 1 << 20)
    f := mem.Failing.New(lim.Alloc(), at)
    r := if kind == 0 { TRoStreamCycle(f.Alloc()) } else { TRoCryptoCycle(f.Alloc()) }
    return (ran: r.ran, oom: r.oom, complete: r.complete, failed: f.Failed(), live: lim.Bytes())
}

// Sweeps every request number of the cycle of kind. Returns how many runs
// reported a range that could not be recorded.
TRoSweep(sys: &System, kind: int): int {
    var at := 0
    var ooms := 0
    for {
        r := TRoRun(sys, kind, at)
        Assert(r.live == 0)
        // A report only follows a real failure, and a run without one ends
        // with every byte acknowledged.
        if r.oom {
            Assert(r.failed > 0)
            ooms += 1
        }
        if r.failed == 0 {
            Assert(r.ran && r.complete)
            break
        }
        at += 1
    }
    Assert(at > 3)
    return ooms
}

test "every allocation failure while STREAM data is acked, lost and resent is survived" (sys: &System) {
    Assert(TRoSweep(sys, 0) > 0)
}

test "every allocation failure while CRYPTO data is acked, lost and resent is survived" (sys: &System) {
    Assert(TRoSweep(sys, 1) > 0)
}

test "a CRYPTO or STREAM range that could not be recorded fails the connection with INTERNAL_ERROR" (sys: &System) {
    h := sys.heap
    var clk := try sim.Sim.New(sys.arena, 1)
    defer clk.Free()
    io := clk.Io()
    now := time.Now(io)
    odcid := CidFromSlice(b"\x83\x94\xc8\xf0\x3e\x51\x57\x08")
    scid := CidFromSlice(b"\x01\x02\x03\x04\x05\x06\x07\x08")
    peer := TestV4(127, 0, 0, 1, 9000)
    var cfg := DefaultConfig
    cfg.idle = time.Seconds(10)
    ecfg := cfg.ToEngineCfg()
    var no_cid: ?Cid = none
    var no_sk: ?&[32]u8 = none
    for which in 0..3 {
        var e := try Engine.New(h, io, false, &ecfg, &odcid, &odcid, &scid, no_cid, no_cid, peer, true, 0, "h3", no_sk, 0, 0)
        defer e.Free()
        // Nothing reported: the connection stays open.
        FailOnRangeOom(mut e, now)
        Assert(e.close.phase == ClosePhase.Open && e.hs_fault.IsNone())
        if which == 0 {
            e.crypto.range_oom = true
        } else if which == 1 {
            e.streams.range_oom = true
        } else {
            e.crypto.range_oom = true
            e.streams.range_oom = true
        }
        FailOnRangeOom(mut e, now)
        Assert(e.close.phase == ClosePhase.Closing)
        match e.hs_fault {
            some(TransportError(code, frame: _)) { Assert(code == ErrInternal) }
            _ { Assert(false) }
        }
        // Both reports are taken.
        Assert(!e.crypto.TakeRangeOom() && !e.streams.TakeRangeOom())
    }
    // A recovery event checks for a report after it handles lost frames.
    for which in 0..2 {
        var e := try Engine.New(h, io, false, &ecfg, &odcid, &odcid, &scid, no_cid, no_cid, peer, true, 0, "h3", no_sk, 0, 0)
        defer e.Free()
        if which == 0 {
            e.crypto.range_oom = true
        } else {
            e.streams.range_oom = true
        }
        try ApplyRecoveryEvent(mut e, now, true)
        Assert(e.close.phase == ClosePhase.Closing)
    }
}
