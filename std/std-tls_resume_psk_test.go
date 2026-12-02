// Why: RFC 8446 4.2.11 makes each side check the other's pre_shared_key, and
// 5.1 forbids a record of another type inside a handshake message; a check
// that never runs can rot unseen.
// What: TestStdTls_ResumePskBlocks (Mk test blocks: a server's identities in
// order up to MaxPskTries, the binder count, a resumed second identity
// selected in the ServerHello; a client refusing a PSK under a suite of
// another hash and dropping it after a HelloRetryRequest for one; records
// inside a NewSessionTicket) and TestStdTls_ResumeGoServerRetryHash (Go's
// server retrying for a suite of another hash than the offered PSK's).
// How: the blocks run through mk test in dev and release beside the
// TLS-RESUME fixture, whose helpers and certificates they use; the Go case
// records what Go's listener reads to see which ClientHello offered a PSK.

package std

import (
	"crypto/tls"
	"net"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

// tlsResumePskBlocks are the Mk test blocks of TestStdTls_ResumePskBlocks,
// every name starting "TLS-PSK".
const tlsResumePskBlocks = `// Fixture of TestStdTls_ResumePskBlocks: the pre_shared_key checks of both
// sides and a NewSessionTicket's records, over the TLS-RESUME fixture's
// helpers and certificates.

import std.crypto
import std.encoding
import std.net
import std.time
import std.x509

// PkTicketMsg writes a NewSessionTicket whose ticket is tl bytes long into
// out and returns its length: lifetime 3600 s, a 1-byte nonce, no
// extensions.
PkTicketMsg(tl: int, out: mut []u8): int {
    var w := Out.New(out)
    w.U8(HsNewTicket)
    at := w.Open(3)
    w.U32(3600)
    w.U32(5)
    w.U8(1)
    w.U8(0)
    w.U16(Trunc[u16](tl))
    for _ in 0..tl {
        w.U8(0xAB)
    }
    w.U16(0)
    w.Close(at, 3)
    return w.at
}

// PkMid runs a loopback ReadHalf (keeping tickets when keep) and a
// WriteHalf under one AES-128-GCM key. The writer sends the first cut bytes
// of a NewSessionTicket with a ticket of tl bytes, an application data
// record holding data, the rest of the ticket, then "y". Returns what the
// reader's first Data call gave ("data <n>" or "alert <code>") and whether
// it kept a session.
PkMid(sys: &System, keep: bool, tl: int, cut: int, data: []u8): Error!str {
    io := sys.io
    l := try net.Listen(io, "127.0.0.1:0")
    defer l.Close()
    addr := try sys.arena.Fmt("127.0.0.1:{p}", (p: l.Port()))
    stream := try net.Dial(io, addr)
    var conn := stream.Conn()
    st := l.Accept(io) else {
        conn.Abandon()
        fail Protocol
    }
    var peer := st.Conn()
    out := PkMidOver(sys, &conn, &peer, keep, tl, cut, data) else e {
        conn.Abandon()
        peer.Abandon()
        fail e
    }
    conn.Abandon()
    peer.Abandon()
    return out
}

PkMidOver(sys: &System, conn: &net.Conn, peer: &net.Conn, keep: bool, tl: int, cut: int, data: []u8): Error!str {
    io := sys.io
    var sec := Secret(kind: crypto.HashKind.Sha256, b: [7; 48])
    var wr := try Box[WriteHalf].New(sys.heap.Alloc(), WriteHalf.New())
    defer wr.Free(sys.heap.Alloc())
    var k1 := TrafficKeyOf(Suite.Aes128Gcm, &sec)
    wr.Mut().aead = Aead.New(&k1)
    var rd := try Box[ReadHalf].New(sys.heap.Alloc(), ReadHalf.New())
    defer rd.Free(sys.heap.Alloc())
    var k2 := TrafficKeyOf(Suite.Aes128Gcm, &sec)
    rd.Mut().aead = Aead.New(&k2)
    if keep {
        var r := Resumption.New()
        r.keep = true
        r.until = time.Wall(io).UnixNanos() + 1_000_000_000_000
        rd.Mut().Keep(&r)
    }
    m := try sys.arena.Slice[u8](4096)
    n := PkTicketMsg(tl, mut m[..])
    try wr.Mut().Send(conn, io, TypeHandshake, m[0..cut])
    try wr.Mut().Send(conn, io, TypeAppData, data)
    if cut < n {
        try wr.Mut().Send(conn, io, TypeHandshake, m[cut..n])
    }
    try wr.Mut().Send(conn, io, TypeAppData, "y".AsBytes())
    sh := Mutex[Shared].New(Shared(fault: none, owe: false, notified: false, rshut: false, wshut: false, down: false,
        writing: false))
    var buf: [16]u8 = [0; 16]
    var alert: u8 = 0
    got := rd.Mut().Data(peer, &sh, io, mut buf[..], mut alert) else {
        -1
    }
    _ = sh.Into()
    kept := rd.Ref().has_session
    if got < 0 {
        return try sys.arena.Fmt("alert {a} kept {k}", (a: alert, k: kept))
    }
    return try sys.arena.Fmt("data {n} kept {k}", (n: got, k: kept))
}

test "TLS-PSK: a record of another type inside a NewSessionTicket is unexpected_message, ticket kept or not" (sys: &System) {
    keeps: [2]bool = [false, true]
    // A ticket a client keeps, and one past MaxTicketMsg it skips.
    sizes: [2]int = [16, MaxTicketMsg]
    // Inside the header, right after it, and inside the body.
    cuts: [3]int = [2, 4, 10]
    for keep in keeps {
        for tl in sizes {
            for cut in cuts {
                Assert(try PkMid(sys, keep, tl, cut, "x".AsBytes()) == "alert 10 kept false")
                // An empty application data record is a record of another
                // type too.
                Assert(try PkMid(sys, keep, tl, cut, b"") == "alert 10 kept false")
            }
            // The whole ticket, then the data: delivered, and the ticket
            // kept when it fits and the client keeps tickets.
            var whole: [4096]u8 = [0; 4096]
            n := PkTicketMsg(tl, mut whole[..])
            want := if keep && tl == 16 { "data 1 kept true" } else { "data 1 kept false" }
            Assert(try PkMid(sys, keep, tl, n, "x".AsBytes()) == want)
        }
    }
}

// PkId is one identity of a pre_shared_key a test offers: a ticket, and
// the PSK its binder is computed with when good (zero bytes otherwise).
struct PkId {
    ticket: [TicketSealedMax]u8
    n: int
    psk: Secret
    good: bool
}

// PkJunk is an identity no ticket key opens, with a zero binder.
PkJunk(): PkId {
    return PkId(ticket: [5; TicketSealedMax], n: 40, psk: Secret(kind: crypto.HashKind.Sha256, b: [0; 48]), good: false)
}

// PkReal is an identity with a ticket of suite sealed under k, issued at
// issued (Unix milliseconds) with the PSK [b; 48]; its binder is good when
// good.
PkReal(io: Io, k: &TicketKey, suite: Suite, issued: i64, b: u8, good: bool): Error!PkId {
    kind := SuiteHash(suite)
    var psk := Secret(kind: kind, b: [0; 48])
    for i in 0..HashLen(kind) {
        psk.b[i] = b
    }
    st := TicketState(suite: suite, issued: issued, age_add: 3, psk: psk)
    var nonce: [12]u8 = [0; 12]
    try crypto.Random(io, mut nonce[..])
    var id := PkId(ticket: [0; TicketSealedMax], n: 0, psk: psk, good: good)
    id.n = SealTicket(k, &nonce, &st, mut id.ticket[..])
    return id
}

// PkHello writes a first ClientHello offering suites, with
// psk_key_exchange_modes and a pre_shared_key offering ids with nb binders
// (each of ids' hash length, then 32 bytes), into out. Returns its length
// and where the pre_shared_key's data starts.
PkHello(io: Io, a: &Arena, suites: []u16, ids: []PkId, nb: int, out: mut []u8): Error!(n: int, at: int) {
    var shares := Shares(x25519: [0; 32], x25519_pub: [0; 32], p256: none, p256_pub: [0; 65])
    defer shares.Wipe()
    try crypto.Random(io, mut shares.x25519[..])
    shares.x25519_pub = crypto.X25519(&shares.x25519, &X25519Base)
    var m := Hello(suites: suites, random: [0; 32], sid: [0; 32], sni: "localhost", alpn: DefaultConfig.alpn, group: GroupX25519,
        cookie: b"")
    try crypto.Random(io, mut m.random[..])
    base := try a.Slice[u8](2048)
    var bw := Out.New(mut base[..])
    WriteHelloPsk(mut bw, &m, &shares, false, b"", true, b"", 0, 0)
    bn := bw.at
    ch := try ParseClientHello(base[4..bn])
    ext := try a.Slice[u8](4096)
    var e := Out.New(mut ext[..])
    e.Bytes(ch.exts)
    e.U16(ExtPreSharedKey)
    x := e.Open(2)
    il := e.Open(2)
    for id in ids {
        e.Vec16(id.ticket[0..id.n])
        e.U32(0)
    }
    e.Close(il, 2)
    bl := e.Open(2)
    for i in 0..nb {
        hl := if i < ids.Len() { HashLen(ids[i].psk.kind) } else { 32 }
        e.U8(Trunc[u8](hl))
        for _ in 0..hl {
            e.U8(0)
        }
    }
    e.Close(bl, 2)
    e.Close(x, 2)
    var w := Out.New(out)
    WriteClientHello(mut w, &ClientHello(version: ch.version, random: ch.random, legacy_id: ch.legacy_id, suites: ch.suites,
        compression: ch.compression, exts: e.b[0..e.at]))
    Assert(!e.full && !w.full)
    n := w.at
    blen := e.at - bl - 2
    cut := n - 2 - blen
    var at := cut + 2
    for i in 0..nb {
        hl := int(out[at])
        if i < ids.Len() && ids[i].good {
            kind := ids[i].psk.kind
            var tc := Transcript.New()
            tc.Add(out[0..cut])
            var th: [48]u8 = [0; 48]
            tc.Sum(kind, mut th[..])
            var s := Schedule.WithPsk(kind, ids[i].psk.Bytes())
            var b: [48]u8 = [0; 48]
            BinderValue(&s.early, th[0..HashLen(kind)], mut b[..])
            s.Wipe()
            (mut out[at + 1..at + 1 + hl]).CopyFrom(b[0..hl])
        }
        at += 1 + hl
    }
    return (n: n, at: n - (e.at - x - 2))
}

// PkAccept offers ids with nb binders to AcceptPsk under k for a suite of
// kind: "index <i> issued <ms>", "none alert <code>" or "err alert <code>".
PkAccept(sys: &System, k: &TicketKey, ids: []PkId, nb: int, kind: crypto.HashKind, now: i64): Error!str {
    msg := try sys.arena.Slice[u8](8192)
    suites: [3]u16 = [0x1301, 0x1302, 0x1303]
    h := try PkHello(sys.io, sys.arena, suites[..], ids, nb, mut msg[..])
    var alert: u8 = 0
    t := Transcript.New()
    r := AcceptPsk(mut alert, k, msg[h.at..h.n], &t, kind, msg[0..h.n], now) else {
        return try sys.arena.Fmt("err alert {a}", (a: alert))
    }
    got := r else {
        return try sys.arena.Fmt("none alert {a}", (a: alert))
    }
    return try sys.arena.Fmt("index {i} issued {s}", (i: got.index, s: got.issued))
}

test "TLS-PSK: a server tries the identities in order, at most MaxPskTries, and checks the binder of the one it opens" (sys: &System) {
    io := sys.io
    var tk := try TicketKey.New(io)
    now := time.Wall(io).UnixNanos() / 1_000_000
    issued := now - 1000
    want := try sys.arena.Fmt("index 1 issued {s}", (s: issued))
    sha256 := crypto.HashKind.Sha256
    // An identity the key does not open, then one it does: index 1.
    two: [2]PkId = [PkJunk(), try PkReal(io, &tk, Suite.Aes128Gcm, issued, 9, true)]
    Assert(try PkAccept(sys, &tk, two[..], 2, sha256, now) == want)
    // Its binder wrong: decrypt_error.
    bad: [2]PkId = [PkJunk(), try PkReal(io, &tk, Suite.Aes128Gcm, issued, 9, false)]
    Assert(try PkAccept(sys, &tk, bad[..], 2, sha256, now) == "err alert 51")
    // As many binders as identities, or illegal_parameter.
    Assert(try PkAccept(sys, &tk, two[..], 1, sha256, now) == "err alert 47")
    Assert(try PkAccept(sys, &tk, two[..], 3, sha256, now) == "err alert 47")
    Assert(try PkAccept(sys, &tk, two[0..1], 2, sha256, now) == "err alert 47")
    // A ticket of another hash than the suite's is passed over, binder
    // unchecked.
    other: [2]PkId = [try PkReal(io, &tk, Suite.Aes256Gcm, issued, 4, false), try PkReal(io, &tk, Suite.Aes128Gcm, issued, 9, true)]
    Assert(try PkAccept(sys, &tk, other[..], 2, sha256, now) == want)
    // The MaxPskTries-th identity is tried: its bad binder is
    // decrypt_error, its good one resumes. One past it is not opened.
    var ids: [MaxPskTries + 1]PkId = [PkJunk(); MaxPskTries + 1]
    last := MaxPskTries - 1
    ids[last] = try PkReal(io, &tk, Suite.Aes128Gcm, issued, 9, false)
    Assert(try PkAccept(sys, &tk, ids[0..MaxPskTries], MaxPskTries, sha256, now) == "err alert 51")
    ids[last].good = true
    at8 := try sys.arena.Fmt("index {i} issued {s}", (i: last, s: issued))
    Assert(try PkAccept(sys, &tk, ids[0..MaxPskTries], MaxPskTries, sha256, now) == at8)
    ids[last] = PkJunk()
    ids[MaxPskTries] = try PkReal(io, &tk, Suite.Aes128Gcm, issued, 9, false)
    Assert(try PkAccept(sys, &tk, ids[..], MaxPskTries + 1, sha256, now) == "none alert 0")
    ids[MaxPskTries].good = true
    Assert(try PkAccept(sys, &tk, ids[..], MaxPskTries + 1, sha256, now) == "none alert 0")
    tk.Wipe()
}

// PkRawHello sends hello in one plaintext record to addr and reads the
// first record of the answer into out: its type and its length.
PkRawHello(io: Io, addr: str, hello: []u8, out: mut []u8, ty: mut u8, n: mut int): bool {
    stream := net.Dial(io, addr) else {
        return false
    }
    conn := stream.Conn()
    var rec: [5]u8 = [22, 3, 1, 0, 0]
    rec[3] = Trunc[u8](hello.Len() >> 8)
    rec[4] = Trunc[u8](hello.Len())
    conn.WriteAll(io, rec[..]) else {}
    conn.WriteAll(io, hello) else {}
    var head: [5]u8 = [0; 5]
    if PkReadFull(io, &conn, mut head[..]) {
        len := (int(head[3]) << 8) | int(head[4])
        if len <= out.Len() && PkReadFull(io, &conn, mut out[0..len]) {
            *ty = head[0]
            *n = len
        }
    }
    conn.Abandon()
    return true
}

// PkReadFull fills buf from conn: false at the end of the stream or a
// failure first.
PkReadFull(io: Io, conn: &net.Conn, buf: mut []u8): bool {
    var got := 0
    for got < buf.Len() {
        k := conn.Read(io, mut buf[got..]) else {
            return false
        }
        if k == 0 {
            return false
        }
        got += k
    }
    return true
}

test "TLS-PSK: a server resumes the second identity of a ClientHello and selects it in its ServerHello" (sys: &System) {
    io := sys.io
    a := sys.arena
    certs := try x509.ParsePem(a, RsLeafPem)
    blocks := try encoding.ParsePem(a, RsKeyPem)
    key := try crypto.ParsePrivateKey(blocks[0].der)
    chain := certs.Done()
    idents: [1]Identity = [Identity(chain: chain[..], key: &key)]
    var tk := try TicketKey.New(io)
    var sc := DefaultConfig
    sc.identities = idents[..]
    sc.tickets = some(&tk)
    now := time.Wall(io).UnixNanos() / 1_000_000
    suites: [1]u16 = [0x1301]
    ids: [2]PkId = [PkJunk(), try PkReal(io, &tk, Suite.Aes128Gcm, now - 1000, 9, true)]
    hello := try a.Slice[u8](4096)
    h := try PkHello(io, a, suites[..], ids[..], 2, mut hello[..])
    l := try net.Listen(io, "127.0.0.1:0")
    defer l.Close()
    addr := try a.Fmt("127.0.0.1:{p}", (p: l.Port()))
    rec := try a.Slice[u8](16384)
    var ty: u8 = 0
    var n := 0
    var sok := false
    var sres := false
    scope s := io.Scope() {
        s.go RsServe(sys.heap, io, &l, &sc, mut sok, mut sres)
        if !PkRawHello(io, addr, hello[0..h.n], mut rec[..], mut ty, mut n) {
            s.Cancel()
        }
    }
    Assert(ty == TypeHandshake && n > 4 && rec[0] == HsServerHello)
    sh := try ParseServerHello(rec[4..n])
    data := try FindExt(sh.exts, ExtPreSharedKey) else {
        Assert(false)
        return
    }
    Assert(try ParsePskSelected(data) == 1)
    tk.Wipe()
}

// PkSeen is what a scripted server saw of a client: whether its first
// ClientHello offered a PSK, and after a HelloRetryRequest whether the
// second one did and the group of its key share; otherwise the type of the
// record the client sent after the ServerHello and, for an alert, its
// description.
struct PkSeen {
    psk1: bool
    psk2: bool
    group2: u16
    ty: u8
    code: u8
}

// PkScripted accepts one connection, reads a ClientHello, and answers it
// with a ServerHello of suite (selecting identity 0 when psk) or, when
// retry, a HelloRetryRequest of suite for P-256; then reads what the
// client sends next into seen.
PkScripted(io: Io, l: &net.Listener, suite: u16, psk: bool, retry: bool, seen: mut PkSeen) {
    st := l.Accept(io) else {
        return
    }
    conn := st.Conn()
    PkScript(io, &conn, suite, psk, retry, seen) else {}
    conn.Abandon()
}

// PkRecord reads one whole record from conn into buf: its type and length.
PkRecord(io: Io, conn: &net.Conn, buf: mut []u8): Error!(ty: u8, n: int) {
    var head: [5]u8 = [0; 5]
    if !PkReadFull(io, conn, mut head[..]) {
        fail Protocol
    }
    len := (int(head[3]) << 8) | int(head[4])
    if len > buf.Len() || !PkReadFull(io, conn, mut buf[0..len]) {
        fail Protocol
    }
    return (ty: head[0], n: len)
}

PkScript(io: Io, conn: &net.Conn, suite: u16, psk: bool, retry: bool, seen: mut PkSeen): Error!void {
    var buf: [4096]u8 = [0; 4096]
    r1 := try PkRecord(io, conn, mut buf[..])
    if r1.ty != TypeHandshake || buf[0] != HsClientHello {
        fail Protocol
    }
    ch := try ParseClientHello(buf[4..r1.n])
    seen.psk1 = (try FindExt(ch.exts, ExtPreSharedKey)).IsSome()
    var sid: [32]u8 = [0; 32]
    (mut sid[0..ch.legacy_id.Len()]).CopyFrom(ch.legacy_id)
    sid_n := ch.legacy_id.Len()
    var ex: [128]u8 = [0; 128]
    var e := Out.New(mut ex[..])
    e.U16(ExtSupportedVersions)
    e.U16(2)
    e.U16(WireTls13)
    e.U16(ExtKeyShare)
    if retry {
        e.U16(2)
        e.U16(GroupP256)
    } else {
        var priv: [32]u8 = [3; 32]
        pub := crypto.X25519(&priv, &X25519Base)
        e.U16(36)
        e.U16(GroupX25519)
        e.U16(32)
        e.Bytes(pub[..])
        if psk {
            e.U16(ExtPreSharedKey)
            e.U16(2)
            e.U16(0)
        }
    }
    random: [32]u8 = if retry { HrrRandom } else { [1; 32] }
    var msg: [256]u8 = [0; 256]
    var w := Out.New(mut msg[..])
    w.U8(TypeHandshake)
    w.U16(WireTls12)
    rl := w.Open(2)
    WriteServerHello(mut w, &ServerHello(version: WireTls12, random: random[..], legacy_id: sid[0..sid_n], suite: suite,
        compression: 0, has_exts: true, exts: e.b[0..e.at]))
    w.Close(rl, 2)
    try conn.WriteAll(io, w.b[0..w.at])
    r2 := try PkRecord(io, conn, mut buf[..])
    seen.ty = r2.ty
    if r2.ty == TypeAlert && r2.n == 2 {
        seen.code = buf[1]
    }
    if !retry || r2.ty != TypeChangeCipherSpec {
        return
    }
    r3 := try PkRecord(io, conn, mut buf[..])
    if r3.ty != TypeHandshake || buf[0] != HsClientHello {
        fail Protocol
    }
    ch2 := try ParseClientHello(buf[4..r3.n])
    seen.psk2 = (try FindExt(ch2.exts, ExtPreSharedKey)).IsSome()
    if ks := try FindExt(ch2.exts, ExtKeyShare) {
        var shares := KeyShares(c: Cursor.New(try ParseKeySharesClient(ks)))
        if s := try shares.Next() {
            seen.group2 = s.group
        }
    }
}

// PkClient runs a client that keeps tickets, offering suites and a session
// of suite s (a made-up ticket and PSK) for localhost, against a scripted
// server answering with suite (and psk, retry as PkScripted); returns what
// the server saw and whether the client's handshake failed.
PkClient(sys: &System, s: Suite, suites: []u16, suite: u16, psk: bool, retry: bool): Error!(seen: PkSeen, failed: bool) {
    io := sys.io
    a := sys.arena
    roots := try x509.ParsePem(a, RsRootPem)
    rs := roots.Done()
    pool := x509.Pool.New(rs[..])
    now := time.Wall(io).UnixNanos()
    var sess := Session.Empty()
    sess.suite = s
    sess.psk = [6; 48]
    sess.ticket_len = 40
    sess.received = now
    sess.until = now + 3_600_000_000_000
    host := "localhost".AsBytes()
    (mut sess.host[0..host.Len()]).CopyFrom(host)
    sess.host_len = host.Len()
    var cc := DefaultConfig
    cc.roots = some(&pool)
    cc.resume = true
    cc.session = some(&sess)
    l := try net.Listen(io, "127.0.0.1:0")
    defer l.Close()
    addr := try a.Fmt("127.0.0.1:{p}", (p: l.Port()))
    var seen := PkSeen(psk1: false, psk2: false, group2: 0, ty: 0, code: 0)
    var failed := false
    scope sc := io.Scope() {
        sc.go PkScripted(io, &l, suite, psk, retry, mut seen)
        if !PkDial(sys.heap, io, addr, &cc, suites, mut failed) {
            sc.Cancel()
        }
    }
    return (seen: seen, failed: failed)
}

// PkDial runs a client under c offering suites over a connection to addr;
// failed reports whether its handshake failed. false when the dial did.
PkDial(h: &Heap, io: Io, addr: str, c: &Config, suites: []u16, failed: mut bool): bool {
    stream := net.Dial(io, addr) else {
        return false
    }
    conn := stream.Conn()
    t := ClientWith(h, io, conn, c, "localhost", suites) else {
        conn.Abandon()
        *failed = true
        return true
    }
    t.Abandon()
    return true
}

test "TLS-PSK: a client refuses a ServerHello taking its PSK with a suite of another hash" (sys: &System) {
    s1301: [2]u16 = [0x1301, 0x1302]
    s1302: [2]u16 = [0x1302, 0x1301]
    // A SHA-256 PSK taken under TLS_AES_256_GCM_SHA384: illegal_parameter.
    r1 := try PkClient(sys, Suite.Aes128Gcm, s1301[..], 0x1302, true, false)
    Assert(r1.failed && r1.seen.psk1 && r1.seen.ty == TypeAlert && r1.seen.code == AlertIllegalParameter)
    // A SHA-384 PSK taken under TLS_AES_128_GCM_SHA256: illegal_parameter.
    r2 := try PkClient(sys, Suite.Aes256Gcm, s1302[..], 0x1301, true, false)
    Assert(r2.failed && r2.seen.psk1 && r2.seen.ty == TypeAlert && r2.seen.code == AlertIllegalParameter)
    // The PSK taken under a suite of its hash, or not taken under another:
    // the client goes on, its next record the dummy ChangeCipherSpec.
    r3 := try PkClient(sys, Suite.Aes128Gcm, s1301[..], 0x1301, true, false)
    Assert(r3.seen.psk1 && r3.seen.ty == TypeChangeCipherSpec)
    r4 := try PkClient(sys, Suite.Aes128Gcm, s1301[..], 0x1302, false, false)
    Assert(r4.seen.psk1 && r4.seen.ty == TypeChangeCipherSpec)
}

test "TLS-PSK: after a HelloRetryRequest for a suite of another hash the second ClientHello offers no PSK" (sys: &System) {
    s1301: [2]u16 = [0x1301, 0x1302]
    s1302: [2]u16 = [0x1302, 0x1301]
    // A SHA-256 PSK, a retry for TLS_AES_256_GCM_SHA384: dropped.
    r1 := try PkClient(sys, Suite.Aes128Gcm, s1301[..], 0x1302, false, true)
    Assert(r1.seen.psk1 && r1.seen.ty == TypeChangeCipherSpec && !r1.seen.psk2 && r1.seen.group2 == GroupP256)
    // A SHA-384 PSK, a retry for TLS_AES_128_GCM_SHA256: dropped.
    r2 := try PkClient(sys, Suite.Aes256Gcm, s1302[..], 0x1301, false, true)
    Assert(r2.seen.psk1 && r2.seen.ty == TypeChangeCipherSpec && !r2.seen.psk2 && r2.seen.group2 == GroupP256)
    // A retry for a suite of the PSK's hash: offered again.
    r3 := try PkClient(sys, Suite.Aes128Gcm, s1301[..], 0x1301, false, true)
    Assert(r3.seen.psk1 && r3.seen.ty == TypeChangeCipherSpec && r3.seen.psk2 && r3.seen.group2 == GroupP256)
}
`

// TestStdTls_ResumePskBlocks runs the TLS-PSK blocks through mk test in dev
// and release.
func TestStdTls_ResumePskBlocks(t *testing.T) {
	blocks := tlsResumeBlocksFixture(t)
	for _, mode := range []string{"dev", "release"} {
		t.Run(mode, func(t *testing.T) {
			root := t.TempDir()
			stdDir := tlsStdDir(t, root, map[string]string{"tls/tests_resumeblocks.mk": blocks, "tls/tests_resumepsk.mk": tlsResumePskBlocks})
			t.Setenv("MK_CACHE", filepath.Join(root, "cache"))
			args := []string{"test", "--std=std.tls", "--run", "TLS-PSK"}
			if mode == "release" {
				args = append(args, "--release")
			}
			out, status := mkCmd(t, root, stdDir, args...)
			if strings.Contains(out, "no usable LLVM") {
				t.Skipf("needs the LLVM toolchain: %s", out)
			}
			if status != 0 || strings.Count(out, "PASS std.tls") != 5 || strings.Contains(out, "FAIL") {
				t.Fatalf("status %d\n%s", status, out)
			}
		})
	}
}

// tlsRecListener records, per accepted connection, the bytes read from it.
type tlsRecListener struct {
	net.Listener
	mu    sync.Mutex
	conns []*tlsRecConn
}

func (l *tlsRecListener) Accept() (net.Conn, error) {
	c, err := l.Listener.Accept()
	if err != nil {
		return nil, err
	}
	rc := &tlsRecConn{Conn: c}
	l.mu.Lock()
	l.conns = append(l.conns, rc)
	l.mu.Unlock()
	return rc, nil
}

// read is what connection i has read so far.
func (l *tlsRecListener) read(i int) []byte {
	l.mu.Lock()
	defer l.mu.Unlock()
	if i >= len(l.conns) {
		return nil
	}
	c := l.conns[i]
	c.mu.Lock()
	defer c.mu.Unlock()
	return append([]byte(nil), c.in...)
}

type tlsRecConn struct {
	net.Conn
	mu sync.Mutex
	in []byte
}

func (c *tlsRecConn) Read(p []byte) (int, error) {
	n, err := c.Conn.Read(p)
	c.mu.Lock()
	c.in = append(c.in, p[:n]...)
	c.mu.Unlock()
	return n, err
}

// tlsHelloPsk reports, for each ClientHello in the plaintext handshake
// records a client sent before its first protected one, whether it carries
// pre_shared_key (41).
func tlsHelloPsk(t *testing.T, b []byte) []bool {
	t.Helper()
	var hs []byte
	for len(b) >= 5 {
		typ, n := b[0], int(b[3])<<8|int(b[4])
		if len(b) < 5+n || typ == 23 {
			break
		}
		if typ == 22 {
			hs = append(hs, b[5:5+n]...)
		}
		b = b[5+n:]
	}
	var out []bool
	for len(hs) >= 4 {
		n := int(hs[1])<<16 | int(hs[2])<<8 | int(hs[3])
		if len(hs) < 4+n {
			t.Fatalf("a handshake message cut short: %x", hs)
		}
		if hs[0] == 1 {
			out = append(out, tlsHelloHasExt(t, hs[4:4+n], 41))
		}
		hs = hs[4+n:]
	}
	return out
}

// tlsHelloHasExt reports whether the ClientHello body ch carries the
// extension ty.
func tlsHelloHasExt(t *testing.T, ch []byte, ty int) bool {
	t.Helper()
	at := 2 + 32
	at += 1 + int(ch[at])
	at += 2 + (int(ch[at])<<8 | int(ch[at+1]))
	at += 1 + int(ch[at])
	end := at + 2 + (int(ch[at])<<8 | int(ch[at+1]))
	if end != len(ch) {
		t.Fatalf("a ClientHello's extensions do not end it: %x", ch)
	}
	for at += 2; at+4 <= end; {
		x, n := int(ch[at])<<8|int(ch[at+1]), int(ch[at+2])<<8|int(ch[at+3])
		if x == ty {
			return true
		}
		at += 4 + n
	}
	return false
}

// TestStdTls_ResumeGoServerRetryHash runs std.tls's client three times
// against Go's server, which wants P-256 and so answers each first
// ClientHello with a HelloRetryRequest. The first connection offers
// TLS_CHACHA20_POLY1305_SHA256 only and keeps a SHA-256 session; the second
// offers it beside TLS_AES_256_GCM_SHA384, which Go's server chooses: the
// SHA-256 PSK is in the first ClientHello and not in the second, and the
// handshake is a full one. The third offers the SHA-384 session it got: it
// is in both ClientHellos and resumes.
func TestStdTls_ResumeGoServerRetryHash(t *testing.T) {
	pki := tlsPeerPKI(t)
	dir := t.TempDir()
	_, _, root := tlsLeafFiles(t, dir, pki, "p256")
	for _, mode := range tlsModes {
		exe := tlsResumeExe(t, "goserver-retry", mode, tlsResumeClientDriver)
		t.Run(mode, func(t *testing.T) {
			inner, err := net.Listen("tcp", "127.0.0.1:0")
			if err != nil {
				t.Fatal(err)
			}
			rl := &tlsRecListener{Listener: inner}
			l := tls.NewListener(rl, &tls.Config{
				Certificates:     []tls.Certificate{pki.leaves["p256"]},
				MinVersion:       tls.VersionTLS13,
				CurvePreferences: []tls.CurveID{tls.CurveP256},
			})
			defer l.Close()
			states := make(chan tls.ConnectionState, 3)
			go func() {
				for i := 0; i < 3; i++ {
					nc, err := l.Accept()
					if err != nil {
						return
					}
					tc := nc.(*tls.Conn)
					tc.SetDeadline(time.Now().Add(60 * time.Second))
					if tc.Handshake() == nil {
						buf := make([]byte, 64)
						for {
							n, err := tc.Read(buf)
							if n > 0 {
								tc.Write(buf[:n])
							}
							if err != nil {
								break
							}
						}
						states <- tc.ConnectionState()
					}
					tc.Close()
				}
			}()
			r := runNative(t, exe, "", l.Addr().String(), root, "4867/4866,4867", "3")
			var got []tls.ConnectionState
			for i := 0; i < 3; i++ {
				select {
				case s := <-states:
					got = append(got, s)
				case <-time.After(30 * time.Second):
					t.Fatalf("Go's server did not finish connection %d: driver exit %d\n%s\n%s", i, r.code, r.stdout, r.stderr)
				}
			}
			if got[1].CipherSuite != tls.TLS_AES_256_GCM_SHA384 {
				t.Skipf("Go's server chose suite %x over TLS_AES_256_GCM_SHA384: it prefers AES-GCM only with hardware support", got[1].CipherSuite)
			}
			want := "resumed=false session=true echoed=true\nresumed=false session=true echoed=true\nresumed=true session=true echoed=true"
			if out := strings.TrimSpace(strings.ReplaceAll(r.stdout, "\r\n", "\n")); out != want || r.code != 0 {
				t.Fatalf("driver exit %d:\n%s\nwant\n%s\n%s", r.code, out, want, r.stderr)
			}
			suites := []uint16{tls.TLS_CHACHA20_POLY1305_SHA256, tls.TLS_AES_256_GCM_SHA384, tls.TLS_AES_256_GCM_SHA384}
			psk := [][]bool{{false, false}, {true, false}, {true, true}}
			for i, s := range got {
				if s.CipherSuite != suites[i] || s.CurveID != tls.CurveP256 || s.DidResume != (i == 2) {
					t.Errorf("connection %d: suite %x curve %v DidResume=%v", i, s.CipherSuite, s.CurveID, s.DidResume)
				}
				hellos := tlsHelloPsk(t, rl.read(i))
				if len(hellos) != 2 || hellos[0] != psk[i][0] || hellos[1] != psk[i][1] {
					t.Errorf("connection %d: pre_shared_key in the ClientHellos %v, want %v", i, hellos, psk[i])
				}
			}
		})
	}
}
