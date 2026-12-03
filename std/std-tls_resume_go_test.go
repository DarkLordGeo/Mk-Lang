// Why: a resumed session must interoperate both ways, so std.tls's client and
// server are checked against Go's crypto/tls as the independent peer.
// What: TestStdTls_ResumeGoServer (std.tls's client resuming against Go's
// server) and TestStdTls_ResumeGoClient (Go's client resuming against
// std.tls's server), with and without a HelloRetryRequest.
// How: each Mk driver is built in dev and release with the fixture of
// std-tls_resume_test.go, and prints whether each connection resumed; the Go
// side reports whether it did too.

package std

import (
	"crypto/tls"
	"crypto/x509"
	"io"
	"net"
	"strings"
	"testing"
	"time"
)

// tlsResumeClientDriver dials argv[1] n times (argv[4]) as a client that
// keeps tickets, trusting the root in argv[2], offering the suites in
// argv[3] ("-" for the default; lists split by "/" are per connection, the
// last one for the rest), each time resuming the session the last
// connection kept; per connection it prints "resumed=<b> session=<b>
// echoed=<b>", or "err <the error>".
const tlsResumeClientDriver = `import std.fs
import std.net
import std.tls
import std.x509

Round(sys: &System, addr: str, base: &tls.Config, prev: ?&tls.Session, suites: []u16, next: mut tls.Session): tls.Error|WriteError!bool {
    io := sys.io
    var c := *base
    c.session = prev
    stream := try net.Dial(io, addr)
    conn := stream.Conn()
    t := tls.FxClient(sys.heap, io, conn, &c, "localhost", suites) else e {
        conn.Abandon()
        try sys.Print("err {e}\n", (e))
        return false
    }
    onerr t.Abandon()
    try t.WriteAll(io, "ping".AsBytes())
    var back: [4]u8 = [0; 4]
    var got := 0
    for got < 4 {
        k := try t.Read(io, mut back[got..])
        if k == 0 {
            break
        }
        got += k
    }
    var kept := false
    if s := try t.Session(io) {
        *next = s
        kept = true
    }
    r := t.Resumed()
    try t.Close(io)
    try sys.Print("resumed={r} session={kept} echoed={e}\n", (r, kept, e: got == 4))
    return kept
}

// Offer is the suites spec names: comma-separated codes, or "-" for the
// client's default three.
Offer(a: &Arena, spec: str): OutOfMemory![]u16 from a {
    var suites := List[u16].New(a)
    if spec == "-" {
        try suites.Push(0x1301)
        try suites.Push(0x1303)
        try suites.Push(0x1302)
    } else {
        for p in spec.Split(",") {
            try suites.Push(Cast[u16](p.ParseInt() else { 0 }))
        }
    }
    list := suites.Done()
    return list[..]
}

Run(sys: &System, a: &Arena): x509.Error|fs.Error|tls.Error|WriteError!void {
    io := sys.io
    certs := try x509.ParsePem(a, try fs.ReadText(a, io, sys.args[2]))
    roots := certs.Done()
    pool := x509.Pool.New(roots[..])
    var cfg := tls.DefaultConfig
    cfg.roots = some(&pool)
    cfg.resume = true
    var specs := List[str].New(a)
    for p in sys.args[3].Split("/") {
        try specs.Push(p)
    }
    n := Cast[int](sys.args[4].ParseInt() else { 2 })
    var x := tls.Session.Empty()
    var y := tls.Session.Empty()
    var have := false
    for i in 0..n {
        offer := try Offer(a, specs[if i < specs.Len() { i } else { specs.Len() - 1 }])
        if i % 2 == 0 {
            p: ?&tls.Session = if have { some(&y) } else { none }
            have = try Round(sys, sys.args[1], &cfg, p, offer, mut x)
        } else {
            p: ?&tls.Session = if have { some(&x) } else { none }
            have = try Round(sys, sys.args[1], &cfg, p, offer, mut y)
        }
    }
    x.Wipe()
    y.Wipe()
}

export Main(sys: &System): WriteError|OutOfMemory!void {
    var arena := try Arena.New(sys.heap)
    defer arena.Free()
    Run(sys, &arena) else e {
        try sys.Print("err {e}\n", (e))
    }
}
`

// tlsResumeServerDriver serves n connections (argv[3]) one after another
// with the chain in argv[1] and the key in argv[2] and one ticket key,
// echoing each until the client ends it; it prints "port <n>" first, then
// per connection "resumed=<b>" or "err <the error>".
const tlsResumeServerDriver = `import std.crypto
import std.encoding
import std.fs
import std.net
import std.tls
import std.x509

Echo(io: Io, c: &tls.Conn, buf: mut []u8): tls.Error!void {
    for {
        k := try c.Read(io, buf)
        if k == 0 {
            return
        }
        try c.WriteAll(io, buf[0..k])
    }
}

Serve(sys: &System, a: &Arena): x509.Error|tls.Error|fs.Error|encoding.Error|crypto.Error|WriteError!void {
    io := sys.io
    certs := try x509.ParsePem(a, try fs.ReadText(a, io, sys.args[1]))
    blocks := try encoding.ParsePem(a, try fs.ReadText(a, io, sys.args[2]))
    key := try crypto.ParsePrivateKey(blocks[0].der)
    all := certs.Done()
    ids: [1]tls.Identity = [tls.Identity(chain: all[..], key: &key)]
    var tk := try tls.TicketKey.New(io)
    defer tk.Wipe()
    var cfg := tls.DefaultConfig
    cfg.identities = ids[..]
    cfg.tickets = some(&tk)
    n := Cast[int](sys.args[3].ParseInt() else { 2 })
    l := try net.Listen(io, "127.0.0.1:0")
    defer l.Close()
    var out := sys.Stdout()
    try Print(mut out, "port {p}\n", (p: l.Port()))
    try out.Flush()
    buf := try a.Slice[u8](16384)
    for _ in 0..n {
        s := try l.Accept(io)
        conn := s.Conn()
        c := tls.Server(sys.heap, io, conn, &cfg) else e {
            conn.Abandon()
            try Print(mut out, "err {e}\n", (e))
            try out.Flush()
            continue
        }
        r := c.Resumed()
        Echo(io, &c, buf) else {}
        c.Close(io) else {
            c.Abandon()
        }
        try Print(mut out, "resumed={r}\n", (r))
        try out.Flush()
    }
}

export Main(sys: &System): WriteError|OutOfMemory!void {
    var arena := try Arena.New(sys.heap)
    defer arena.Free()
    Serve(sys, &arena) else e {
        try sys.Print("err {e}\n", (e))
    }
}
`

// TestStdTls_ResumeGoServer runs std.tls's client three times against Go's
// server, each connection resuming the ticket of the one before: Go's
// server must see the second and third resumed, over each suite, and after
// a HelloRetryRequest for P-256, where the second ClientHello carries the
// PSK with a binder over the restarted transcript.
func TestStdTls_ResumeGoServer(t *testing.T) {
	pki := tlsPeerPKI(t)
	dir := t.TempDir()
	_, _, root := tlsLeafFiles(t, dir, pki, "p256")
	cases := []struct {
		name   string
		suites string
		curves []tls.CurveID
		suite  uint16
	}{
		{"aes128gcm", "4865", nil, tls.TLS_AES_128_GCM_SHA256},
		{"aes256gcm", "4866", nil, tls.TLS_AES_256_GCM_SHA384},
		{"chacha20poly1305", "4867", nil, tls.TLS_CHACHA20_POLY1305_SHA256},
		{"p256 through HelloRetryRequest", "-", []tls.CurveID{tls.CurveP256}, 0},
		{"p256 HRR aes256", "4866", []tls.CurveID{tls.CurveP256}, tls.TLS_AES_256_GCM_SHA384},
	}
	for _, mode := range tlsModes {
		exe := tlsResumeExe(t, "goserver", mode, tlsResumeClientDriver)
		for _, c := range cases {
			t.Run(mode+"/"+c.name, func(t *testing.T) {
				cfg := &tls.Config{
					Certificates:     []tls.Certificate{pki.leaves["p256"]},
					MinVersion:       tls.VersionTLS13,
					CurvePreferences: c.curves,
				}
				l, err := tls.Listen("tcp", "127.0.0.1:0", cfg)
				if err != nil {
					t.Fatal(err)
				}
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
							io.Copy(tc, tc)
							states <- tc.ConnectionState()
						}
						tc.Close()
					}
				}()
				r := runNative(t, exe, "", l.Addr().String(), root, c.suites, "3")
				want := "resumed=false session=true echoed=true\nresumed=true session=true echoed=true\nresumed=true session=true echoed=true"
				if got := strings.TrimSpace(strings.ReplaceAll(r.stdout, "\r\n", "\n")); got != want || r.code != 0 {
					t.Fatalf("driver exit %d:\n%s\nwant\n%s\n%s", r.code, got, want, r.stderr)
				}
				for i := 0; i < 3; i++ {
					select {
					case s := <-states:
						if s.DidResume != (i > 0) {
							t.Errorf("connection %d: Go's server DidResume=%v", i, s.DidResume)
						}
						if c.suite != 0 && s.CipherSuite != c.suite {
							t.Errorf("connection %d: suite %x, want %x", i, s.CipherSuite, c.suite)
						}
						if c.curves != nil && s.CurveID != c.curves[0] {
							t.Errorf("connection %d: curve %v", i, s.CurveID)
						}
					case <-time.After(30 * time.Second):
						t.Fatalf("Go's server did not finish connection %d", i)
					}
				}
			})
		}
	}
}

// TestStdTls_ResumeGoClient runs Go's client three times against std.tls's
// server with one session cache: the second and third connections must
// resume on both sides, also when the server asks for P-256 with a
// HelloRetryRequest and checks the binder of the second ClientHello.
func TestStdTls_ResumeGoClient(t *testing.T) {
	pki := tlsPeerPKI(t)
	cases := []struct {
		name   string
		curves []tls.CurveID
	}{
		{"x25519", nil},
		{"p256 through HelloRetryRequest", []tls.CurveID{tls.CurveP384, tls.CurveP256}},
	}
	roots := x509.NewCertPool()
	roots.AddCert(pki.root)
	for _, mode := range tlsModes {
		exe := tlsResumeExe(t, "goclient", mode, tlsResumeServerDriver)
		for _, c := range cases {
			t.Run(mode+"/"+c.name, func(t *testing.T) {
				addr, wait := tlsServeExe(t, exe, pki.leaves["p256"], "3")
				cache := tls.NewLRUClientSessionCache(4)
				for i := 0; i < 3; i++ {
					conn, err := tls.DialWithDialer(&net.Dialer{Timeout: 30 * time.Second}, "tcp", addr, &tls.Config{
						RootCAs: roots, ServerName: "localhost", MinVersion: tls.VersionTLS13,
						ClientSessionCache: cache, CurvePreferences: c.curves,
					})
					if err != nil {
						t.Fatalf("connection %d: %v\n%s", i, err, wait())
					}
					conn.SetDeadline(time.Now().Add(30 * time.Second))
					if _, err := conn.Write([]byte("ping")); err != nil {
						t.Fatal(err)
					}
					back := make([]byte, 4)
					if _, err := io.ReadFull(conn, back); err != nil || string(back) != "ping" {
						t.Fatalf("connection %d: echo %q %v", i, back, err)
					}
					if conn.ConnectionState().DidResume != (i > 0) {
						t.Errorf("connection %d: Go's client DidResume=%v", i, conn.ConnectionState().DidResume)
					}
					if c.curves != nil && conn.ConnectionState().CurveID != tls.CurveP256 {
						t.Errorf("connection %d: curve %v", i, conn.ConnectionState().CurveID)
					}
					conn.Close()
				}
				got := strings.ReplaceAll(wait(), "\r\n", "\n")
				if want := "resumed=false\nresumed=true\nresumed=true"; got != want {
					t.Errorf("server driver:\n%s\nwant\n%s", got, want)
				}
			})
		}
	}
}
