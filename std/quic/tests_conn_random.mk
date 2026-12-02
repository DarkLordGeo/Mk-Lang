// Why: a connection's Engine seeds the generator that picks which
// application packet numbers it skips, its defence against a peer that
// acknowledges packets it never received. A draw that fails leaves the seed
// a constant, so every connection would skip the same packet numbers and a
// peer could acknowledge around them; a connection must not open then.
//
// What: tests that Engine.New, for a client and for a server, and
// QConn.NewClient fail when the seed's draw fails, with Canceled from
// QConn.NewClient, and open when it does not.
//
// How: LrIo from tests_listen_random.mk, the native table with one chosen
// random draw failing, so the draw counted is the seed's and the UDP socket
// is a real one on 127.0.0.1.

import std.net

test "Engine.New fails when the packet-number skip seed cannot be drawn" (sys: &System) {
    h := sys.heap
    ecfg := DefaultConfig.ToEngineCfg()
    dcid := CidFromSlice(b"\x10\x20\x30\x40\x50\x60\x70\x80")
    scid := CidFromSlice(b"\x01\x02\x03\x04\x05\x06\x07\x08")
    peer := TestV4(127, 0, 0, 1, 9001)
    var no_cid: ?Cid = none
    var no_sk: ?&[32]u8 = none

    // Engine.New draws once, the seed: a client and a server alike.
    for server in [false, true] {
        init_scid: ?Cid = if server { some(scid) } else { no_cid }
        io := LrIo(0)
        var e := Engine.New(h, io, server, &ecfg, &dcid, &dcid, &scid, init_scid, no_cid, peer, !server, 0, "h3",
            no_sk, 0, 0) else {
            Assert(Lr.draws.Load() == 1)
            continue
        }
        e.Free()
        Assert(false)
    }

    for server in [false, true] {
        init_scid: ?Cid = if server { some(scid) } else { no_cid }
        io := LrIo(-1)
        var e := try Engine.New(h, io, server, &ecfg, &dcid, &dcid, &scid, init_scid, no_cid, peer, !server, 0, "h3",
            no_sk, 0, 0)
        Assert(Lr.draws.Load() == 1)
        e.Free()
    }
}

test "QConn.NewClient fails with Canceled when the packet-number skip seed cannot be drawn" (sys: &System) {
    h := sys.heap
    peer := TestV4(127, 0, 0, 1, 9001)

    // Draws 0 and 1 are the two connection IDs, 2 the seed.
    io := LrIo(2)
    var udp := try net.Bind(io, "127.0.0.1:0")
    sock := udp.Share()
    qc := QConn.NewClient(h, io, sock, peer, &DefaultConfig) else e {
        sock.Close()
        r := match e {
            Canceled { 1 }
            _ { 2 }
        }
        Assert(r == 1)
        Assert(Lr.draws.Load() == 3)
        return
    }
    qc.MuxAbandon()
    Assert(false)
}

test "QConn.NewClient opens when every draw is answered" (sys: &System) {
    h := sys.heap
    peer := TestV4(127, 0, 0, 1, 9001)
    io := LrIo(-1)
    var udp := try net.Bind(io, "127.0.0.1:0")
    sock := udp.Share()
    onerr sock.Close()
    var qc := try QConn.NewClient(h, io, sock, peer, &DefaultConfig)
    Assert(Lr.draws.Load() == 3)
    qc.MuxAbandon()
}
