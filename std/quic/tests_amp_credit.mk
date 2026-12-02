// Why: before it validates a client's address, a server may send that
// address at most three times the bytes it received from it (RFC 9000 8.1);
// a byte credited twice, or from another address, lets a spoofed Initial
// turn the server into an amplifier.
//
// What: tests that a server Engine credits datagrams from the unvalidated
// peer address only (other ports, hosts and families give nothing), still
// credits a datagram from that address whose packets are all discarded, and
// that a connection an Endpoint creates credits its first Initial once and
// sends at most three times it.
//
// How: crafted client Initials over std.sim; budgets read with
// RemainingAmpBudget, sent bytes summed over BuildNextDatagram. Helper names
// start with Am.

import std.crypto
import std.encoding
import std.net
import std.sim
import std.time
import std.tls
import std.x509

// AmSeal seals a client Initial with packet number pn into a zeroed
// 1,200-byte datagram and returns the packet's length.
AmSeal(k: mut KeyRing, dcid: &Cid, scid: &Cid, pn: i64, out: mut []u8, now: time.Instant): int {
    for i in 0..out.Len() {
        out[i] = 0
    }
    return SealLongTest(k, Space.Initial, dcid, scid, pn, b"\x06\x00\x04test", out, now, time.Millis(10)).Must()
}

// AmSendAll queues 8,000 bytes of Initial CRYPTO data and builds datagrams
// until none is allowed; returns the bytes built for dst.
AmSendAll(e: mut Engine, dst: &net.Addr, now: time.Instant): int {
    var big: [8000]u8 = [0x5a; 8000]
    e.crypto.Queue(e.h.Alloc(), Space.Initial, big[..]) else {
        Assert(false)
    }
    var out: [MaxSendDatagram]u8 = [0; MaxSendDatagram]
    var sent := 0
    for _ in 0..64 {
        built := BuildNextDatagram(e, mut out[..], now) else { break }
        Assert(AddrEqual(&built.dst, dst))
        sent += built.len
    }
    return sent
}

test "server credits the 3x send budget only for datagrams from the unvalidated peer address" (sys: &System) {
    h := sys.heap
    var clk := try sim.Sim.New(sys.arena, 91)
    defer clk.Free()
    io := clk.Io()
    now := time.Now(io)

    dcid := CidFromSlice(b"\x31\x32\x33\x34\x35\x36\x37\x38")
    cscid := CidFromSlice(b"\xc1\xc2\xc3\xc4\xc5\xc6\xc7\xc8")
    sscid := CidFromSlice(b"\x51\x52\x53\x54\x55\x56\x57\x58")
    peer := TestV4(192, 0, 2, 1, 4433)
    others: [4]net.Addr = [
        TestV4(192, 0, 2, 1, 4434),
        TestV4(192, 0, 2, 2, 4433),
        TestV4(198, 51, 100, 7, 9),
        net.Addr(ip: [0x20, 0x01, 0x0d, 0xb8, 0, 0, 0, 0, 0, 0, 0, 0, 192, 0, 2, 1], port: 4433, v6: true),
    ]
    ecfg := DefaultConfig.ToEngineCfg()
    var no_cid: ?Cid = none
    var no_sk: ?&[32]u8 = none
    one := MinInitialDatagramLen
    for i in 0..others.Len() {
        var e := try Engine.New(h, io, true, &ecfg, &dcid, &dcid, &sscid, some(cscid), no_cid, peer, false, 0, "h3", no_sk, 0, 0)
        var ck := KeyRing.New(&dcid, true)
        var d: [MinInitialDatagramLen]u8 = [0; MinInitialDatagramLen]
        Assert(e.RemainingAmpBudget(&peer) == 0)

        _ = AmSeal(mut ck, &dcid, &cscid, 0, mut d[..], now)
        ProcessDatagram(mut e, io, mut d[..], peer, now)
        Assert(e.any_pkt_processed && !e.IsDead())
        Assert(e.RemainingAmpBudget(&peer) == 3 * one)

        // The same connection's DCID from another address credits nothing.
        _ = AmSeal(mut ck, &dcid, &cscid, 1, mut d[..], now)
        ProcessDatagram(mut e, io, mut d[..], others[i], now)
        Assert(e.RemainingAmpBudget(&peer) == 3 * one)

        // A datagram from the peer whose only packet fails to open still
        // counts (RFC 9000 8.1).
        n := AmSeal(mut ck, &dcid, &cscid, 2, mut d[..], now)
        d[n - 1] = d[n - 1] ^ 0xff
        ProcessDatagram(mut e, io, mut d[..], peer, now)
        Assert(!e.IsDead())
        Assert(e.RemainingAmpBudget(&peer) == 6 * one)

        sent := AmSendAll(mut e, &peer, now)
        Assert(sent > 0 && sent <= 6 * one)
        ck.Wipe()
        e.Free()
    }
}

test "endpoint connection credits its first Initial once and sends at most 3x before validation" (sys: &System) {
    a := sys.arena
    h := sys.heap
    var clk := try sim.Sim.New(a, 92)
    defer clk.Free()
    io := clk.Io()
    nc := io.NoCancel()

    certs := (try x509.ParsePem(a, QtLeafPem)).Done()
    blocks := try encoding.ParsePem(a, QtKeyPem)
    key := try crypto.ParsePrivateKey(blocks[0].der)
    ids: [1]tls.Identity = [tls.Identity(chain: certs[..], key: &key)]
    var tls_srv := tls.DefaultConfig
    tls_srv.identities = ids[..]
    var scfg := DefaultConfig
    scfg.tls = some(&tls_srv)
    var ep := try Endpoint.Listen(h, io, &scfg, "127.0.0.1:0", "h3")
    defer ep.EpAbandon()

    dcid := CidFromSlice(b"\x41\x42\x43\x44\x45\x46\x47\x48")
    cscid := CidFromSlice(b"\xd1\xd2\xd3\xd4\xd5\xd6\xd7\xd8")
    peer := TestV4(127, 0, 0, 1, 44001)
    var ck := KeyRing.New(&dcid, true)
    defer ck.Wipe()
    var d: [MinInitialDatagramLen]u8 = [0; MinInitialDatagramLen]
    _ = AmSeal(mut ck, &dcid, &cscid, 0, mut d[..], time.Now(io))
    DispatchWithEp(&ep.core, io, d[..], peer)

    var g := ep.core.Ref().st.Lock(nc).Must()
    item := g.Mut().accept_q.Pop()
    g.Unlock()
    AcceptEntry(conn: packed, created_at: _) := item.Must()
    var qc := packed.Unpack(h)
    defer qc.MuxAbandon()

    // Drive the connection's inbox by hand, as its driver does.
    var rx: [MinInitialDatagramLen]u8 = [0; MinInitialDatagramLen]
    epr := ep.core.Ref()
    slot := epr.PopInbox(qc.ep_conn_idx, qc.ep_conn_gen).Must()
    info := epr.ReadAndFreeSlot(slot, mut rx[..])
    Assert(info.len == MinInitialDatagramLen && AddrEqual(&info.from, &peer))
    Assert(epr.PopInbox(qc.ep_conn_idx, qc.ep_conn_gen).IsNone())
    now := time.Now(nc)
    var ge := qc.eng.Lock(nc).Must()
    e := mut *ge.Mut()
    ProcessDatagram(e, nc, mut rx[0..info.len], info.from, now)
    Assert(e.any_pkt_processed)
    Assert(e.RemainingAmpBudget(&peer) == 3 * MinInitialDatagramLen)
    sent := AmSendAll(e, &peer, now)
    Assert(sent > 0 && sent <= 3 * MinInitialDatagramLen)
    ge.Unlock()
}
