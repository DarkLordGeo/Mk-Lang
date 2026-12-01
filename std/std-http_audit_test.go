// Why: HTTP/1.1, HTTP/2, and HTTP/3 Accept-Encoding: br transfers plus 64 MiB
// Response.Flush streaming under a strict 2 MiB mem.Limit cap need self-contained E2E proof.
//
// What: TestStdHttpAudit_BrotliE2E_H1_H2_H3 and TestStdHttpAudit_Flush64MiB_Under2MiBLimit.
//
// How: starts local Mk TLS+QUIC servers using tlsPeerPKI certs for H1/H2/H3 br
// decoding, verifies `FlushTo` 64 MiB under strict 2 MiB mem.Limit, and streams
// 64 MiB live through http.Server + Response.Flush over H1 & H2.

package std

import (
	"path/filepath"
	"strings"
	"testing"
)

func TestStdHttpAudit_BrotliE2E_H1_H2_H3(t *testing.T) {
	t.Parallel()
	pki := tlsPeerPKI(t)
	chainPath, keyPath, caPath := tlsLeafFiles(t, t.TempDir(), pki, "p256")
	_ = pki

	src := `import std.compress
import std.crypto
import std.encoding
import std.fs
import std.http
import std.quic
import std.tls
import std.url
import std.x509

const FoxBr: []u8 = b"\x0b\x15\x80The quick brown fox jumps over the lazy dog\x03"
const DictBr: [94]u8 = [
    0x1b, 0x4f, 0x0a, 0x10, 0x9c, 0x09, 0x36, 0x4e, 0xa8, 0x77, 0x37, 0xbc, 0x26, 0x33, 0x63, 0xa3,
    0xd3, 0x20, 0x67, 0x78, 0x7a, 0xf2, 0x0d, 0x2d, 0xac, 0x41, 0xca, 0xe6, 0xf2, 0x32, 0x18, 0x1c,
    0xb0, 0xf7, 0xe0, 0xfb, 0x8b, 0x4d, 0x8b, 0xdb, 0xa0, 0xba, 0x39, 0xb3, 0xe7, 0x45, 0x61, 0xec,
    0x8a, 0x51, 0xcc, 0xc7, 0x3e, 0x1e, 0x52, 0x2b, 0x97, 0x6a, 0x86, 0xab, 0x3e, 0xd8, 0x90, 0xc4,
    0x4f, 0x8b, 0xf2, 0x5c, 0x34, 0x44, 0xc0, 0x0c, 0x19, 0x39, 0xc4, 0xfc, 0x40, 0x50, 0x04, 0xc4,
    0x12, 0x1c, 0x51, 0xa0, 0x5c, 0x41, 0xd3, 0xc5, 0x87, 0xf1, 0x97, 0x05, 0x00, 0xd0,
]
const NoHdr: []http.Header = []
const BrOnly: []compress.Content = [compress.BrotliContent]

struct BrApp {
    n: int
}

HandleBr(app: &BrApp, a: &Arena, io: Io, req: &http.Request, res: mut http.Response, link: &http.Link): http.Error!void {
    _ = app
    if req.path == "/ae" {
        ae := req.Header("accept-encoding") else { "" }
        try res.Body(ae.AsBytes())
        return
    }
    if req.path == "/fox" {
        try res.Header("Content-Encoding", "br")
        try res.Body(FoxBr)
        return
    }
    if req.path == "/dict" {
        try res.Header("Content-Encoding", "br")
        try res.Body(DictBr[..])
        return
    }
    if req.path == "/dict-flush" {
        try res.Header("Content-Encoding", "br")
        try res.Body(DictBr[0..30])
        try res.Flush(io, link)
        try res.Body(DictBr[30..94])
        return
    }
    res.Status(404)
}

RunServe(srv: &http.Server, o: &http.ServerOptions, app: &BrApp) {
    srv.Serve(o, app, HandleBr) else {}
}

DriveCli(c: &http.Client, io: Io) {
    c.Drive(io) else {}
}

VerNum(v: http.HttpVersion): int {
    return match v {
        .Http10 { 10 }
        .Http11 { 11 }
        .Http2 { 2 }
        .Http3 { 3 }
        _ { -1 }
    }
}

ReadExBody(a: &Arena, ex: mut http.Exchange): ReadError|OutOfMemory![]u8 from a {
    var none_buf: [0]u8 = []
    var body := List[u8].New(a)
    var buf: [4096]u8 = [0; 4096]
    var r := ex.Body(mut none_buf[..])
    for {
        n := try r.Read(mut buf[..])
        if n == 0 {
            break
        }
        try body.Extend(buf[0..n])
    }
    return body.Done()[..]
}

TryCheckOne(c: &http.Client, a: &Arena, io: Io, url_s: str, want_ver: int, want_prefix: str, want_len: int): http.Error|url.Error|ReadError|OutOfMemory!bool {
    var sub := try a.Sub()
    defer sub.Free()
    u := try url.Parse(&sub, url_s, none)
    req := http.ClientRequest(method: "GET", url: &u, headers: NoHdr, body: "".AsBytes())
    var ex := try c.Do(&sub, io, &req)
    onerr ex.Abandon()
    if ex.status != 200 || VerNum(ex.Version()) != want_ver {
        ex.Abandon()
        return false
    }
    bs := try ReadExBody(&sub, mut ex)
    try ex.Close(io)
    if bs.Len() != want_len {
        return false
    }
    s := str.From(bs) else { return false }
    return s.StartsWith(want_prefix)
}

CheckOne(c: &http.Client, a: &Arena, io: Io, url_s: str, want_ver: int, want_prefix: str, want_len: int): bool {
    return TryCheckOne(c, a, io, url_s, want_ver, want_prefix, want_len) else { false }
}

export Main(sys: &System): http.Error|tls.Error|x509.Error|encoding.Error|crypto.Error|fs.Error|OutOfMemory|WriteError!void {
    io := sys.io
    a := sys.arena
    certs := try x509.ParsePem(a, try fs.ReadText(a, io, sys.args[1]))
    blocks := try encoding.ParsePem(a, try fs.ReadText(a, io, sys.args[2]))
    key := try crypto.ParsePrivateKey(blocks[0].der)
    roots := try x509.ParsePem(a, try fs.ReadText(a, io, sys.args[3]))
    pool := x509.Pool.New(roots.Done()[..])

    all := certs.Done()
    ids: [1]tls.Identity = [tls.Identity(chain: all[..], key: &key)]
    var srv_tls := tls.DefaultConfig
    srv_tls.identities = ids[..]
    srv_alpn: [2]str = ["h2", "http/1.1"]
    srv_tls.alpn = srv_alpn[..]

    var srv_q := quic.DefaultConfig
    srv_q.tls = some(&srv_tls)
    srv_q.streams = 64

    var o := http.DefaultServerOptions
    o.h2 = true
    o.secure = some(tls.Acceptor(&srv_tls))
    o.h3 = some(quic.Acceptor(&srv_q))

    var srv := try http.Server.Listen(sys, "127.0.0.1:0")
    defer srv.Close()
    port := srv.Port()
    app := BrApp(n: 0)

    dict_prefix := "the quick brown fox jumps over the lazy dog with static dictionary"

    scope top := io.Scope() {
        defer top.Cancel()
        top.go RunServe(&srv, &o, &app)

        // 1. HTTP/1.1 over TLS (alpn http/1.1) with BrotliContent
        var t1 := tls.DefaultConfig
        t1.roots = some(&pool)
        a1: [1]str = ["http/1.1"]
        t1.alpn = a1[..]
        var l1 := http.DefaultClientLimits
        l1.secure = some(tls.Connector(&t1))
        l1.decoders = BrOnly
        c1 := http.Client.New(sys.heap, l1)
        defer c1.Close()
        Assert(CheckOne(&c1, a, io, try a.Fmt("https://localhost:{p}/ae", (p: port)), 11, "br", 2))
        Assert(CheckOne(&c1, a, io, try a.Fmt("https://localhost:{p}/fox", (p: port)), 11, "The quick brown", 43))
        Assert(CheckOne(&c1, a, io, try a.Fmt("https://localhost:{p}/dict-flush", (p: port)), 11, dict_prefix, 2640))

        // 2. HTTP/2 over TLS (DefaultDecoders -> Accept-Encoding includes br)
        var t2 := tls.DefaultConfig
        t2.roots = some(&pool)
        a2: [2]str = ["h2", "http/1.1"]
        t2.alpn = a2[..]
        var l2 := http.DefaultClientLimits
        l2.h2 = true
        l2.decoders = http.DefaultDecoders
        l2.secure = some(tls.Connector(&t2))
        c2 := http.Client.New(sys.heap, l2)
        defer c2.Close()
        Assert(CheckOne(&c2, a, io, try a.Fmt("https://localhost:{p}/ae", (p: port)), 2, "gzip, deflate, zstd, br", 23))
        Assert(CheckOne(&c2, a, io, try a.Fmt("https://localhost:{p}/fox", (p: port)), 2, "The quick brown", 43))
        Assert(CheckOne(&c2, a, io, try a.Fmt("https://localhost:{p}/dict-flush", (p: port)), 2, dict_prefix, 2640))

        // 3. HTTP/3 over QUIC loopback
        var t3 := tls.DefaultConfig
        t3.roots = some(&pool)
        var q3 := quic.DefaultConfig
        q3.tls = some(&t3)
        var l3 := http.DefaultClientLimits
        l3.h3 = some(quic.Connector(&q3))
        l3.h3_direct = true
        l3.decoders = BrOnly
        c3 := http.Client.New(sys.heap, l3)
        defer c3.Close()
        scope dr := io.Scope() {
            dr.go DriveCli(&c3, io)
            defer c3.Stop()
            Assert(try c3.WaitDriving(io))
            Assert(CheckOne(&c3, a, io, try a.Fmt("https://localhost:{p}/ae", (p: port)), 3, "br", 2))
            Assert(CheckOne(&c3, a, io, try a.Fmt("https://localhost:{p}/fox", (p: port)), 3, "The quick brown", 43))
            Assert(CheckOne(&c3, a, io, try a.Fmt("https://localhost:{p}/dict", (p: port)), 3, dict_prefix, 2640))
            Assert(CheckOne(&c3, a, io, try a.Fmt("https://localhost:{p}/dict-flush", (p: port)), 3, dict_prefix, 2640))
        }
    }
    var out := sys.Stdout()
    try Print(mut out, "h1+h2+h3 br ok\n")
}
`
	exe := buildNative(t, nil, src)
	r := runNative(t, exe, "", chainPath, keyPath, caPath)
	if r.code != 0 || !strings.Contains(r.stdout, "h1+h2+h3 br ok") {
		t.Fatalf("H1/H2/H3 br test failed (code=%d):\nstdout:\n%s\nstderr:\n%s", r.code, r.stdout, r.stderr)
	}
}

func TestStdHttpAudit_Flush64MiB_Under2MiBLimit(t *testing.T) {
	// 1. Run std.http's in-module 64 MiB FlushTo test under strict 2 MiB mem.Limit arena cap.
	root := t.TempDir()
	stdDir := htStd(t, root, nil)
	t.Setenv("MK_CACHE", filepath.Join(root, "cache"))
	out, status := mkCmd(t, root, stdDir, "test", "--std=std.http", "--release", "--run", "64 MiB under strict 2 MiB")
	if status != 0 || !strings.Contains(out, "PASS std.http") {
		t.Fatalf("std.http 64 MiB mem.Limit test failed (status=%d):\n%s", status, out)
	}

	// 2. End-to-end 64 MiB Response.Flush(io, link) streaming over HTTP/1.1 & H2C.
	src := `import std.http
import std.url

const NoHdr: []http.Header = []

struct FlushApp {
    n: int
}

HandleFlush64(app: &FlushApp, a: &Arena, io: Io, req: &http.Request, res: mut http.Response, link: &http.Link): http.Error!void {
    _ = app
    if req.path != "/stream64" {
        res.Status(404)
        return
    }
    res.Status(200)
    var chunk := try a.Slice[u8](65536)
    for ci in 0..1024 {
        for j in 0..65536 {
            chunk[j] = Trunc[u8]((ci * 31 + j) & 0xFF)
        }
        try res.Body(chunk[..])
        try res.Flush(io, link)
    }
}

RunSrv(srv: &http.Server, o: &http.ServerOptions, app: &FlushApp) {
    srv.Serve(o, app, HandleFlush64) else {}
}

export Main(sys: &System): http.Error|url.Error|WriteError!void {
    io := sys.io
    var o := http.DefaultServerOptions
    o.h2c = true
    var srv := try http.Server.Listen(sys, "127.0.0.1:0")
    defer srv.Close()
    port := srv.Port()
    app := FlushApp(n: 0)

    scope s := io.Scope() {
        defer s.Cancel()
        s.go RunSrv(&srv, &o, &app)

        for use_h2 in [false, true] {
            var lims := http.DefaultClientLimits
            lims.h2c = use_h2
            c := http.Client.New(sys.heap, lims)
            defer c.Close()
            u := url.Parse(sys.arena, try sys.arena.Fmt("http://127.0.0.1:{p}/stream64", (p: port)), none).Must()
            req := http.ClientRequest(method: "GET", url: &u, headers: NoHdr, body: "".AsBytes())
            var ex := try c.Do(sys.arena, io, &req)
            onerr ex.Abandon()
            Assert(ex.status == 200)
            var rbuf: [65536]u8 = [0; 65536]
            var body := ex.Body(mut rbuf[..])
            var got_bytes: i64 = 0
            var buf: [65536]u8 = [0; 65536]
            for {
                n := body.Read(mut buf[..]).Must()
                if n == 0 {
                    break
                }
                for k in 0..n {
                    ci := got_bytes / 65536
                    j := got_bytes % 65536
                    if buf[k] != Trunc[u8]((ci * 31 + j) & 0xFF) {
                        Panic("byte mismatch in 64 MiB E2E Flush stream")
                    }
                    got_bytes += 1
                }
            }
            try ex.Close(io)
            Assert(got_bytes == 67108864)
        }
    }
    var out := sys.Stdout()
    try Print(mut out, "flush 64MiB H1+H2 ok\n")
}
`
	exe := buildNative(t, nil, src, "--release")
	r := runNative(t, exe, "")
	if r.code != 0 || !strings.Contains(r.stdout, "flush 64MiB H1+H2 ok") {
		t.Fatalf("E2E 64 MiB Flush test failed (code=%d):\nstdout:\n%s\nstderr:\n%s", r.code, r.stdout, r.stderr)
	}
}
