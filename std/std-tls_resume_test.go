// Why: session resumption skips the certificate check, so the PSK binder, the
// ticket and the fallback to a full handshake must hold against independent
// oracles: RFC 8448's resumed trace and Go's crypto/tls on both sides.
// What: TestStdTls_ResumeRFC8448 (the resumption PSK, the PSK key schedule, the
// binder a client writes and a server checks, a NewSessionTicket kept from
// records cut anywhere), TestStdTls_ResumeBlocks (Mk test blocks: full then
// resumed handshakes on each suite, tampered binders, unknown, expired and
// foreign tickets, opt-in on both sides), TestStdTls_ResumeGoServer and
// TestStdTls_ResumeGoClient (std.tls resuming against Go and Go against
// std.tls, with and without a HelloRetryRequest).
// How: the Mk side reaches private entries through a fixture written into a
// copy of std/tls; the traces are read from Mk-evidence/rfc/rfc8448.txt with
// tlsTrace, and each case runs in dev and release.

package std

import (
	"bytes"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"
)

// tlsResumeFixture exports the private entries the resumption drivers use.
const tlsResumeFixture = `// Fixture of the std-tls resumption tests: private entries, exported.

import std.crypto
import std.net
import std.time

FxRsSecret(b: []u8): Secret {
    var s := Secret(kind: crypto.HashKind.Sha256, b: [0; 48])
    (mut s.b[0..b.Len()]).CopyFrom(b)
    return s
}

/// FxRsResMaster is the resumption master secret of master over the
/// transcript hash (SHA-256).
export FxRsResMaster(master: []u8, hash: []u8, out: mut []u8): int {
    m := FxRsSecret(master)
    var r := DeriveSecret(&m, "res master", hash)
    (mut out[0..32]).CopyFrom(r.Bytes())
    r.Wipe()
    return 32
}

/// FxRsPsk is the PSK of a ticket with nonce under the resumption master
/// secret res (SHA-256).
export FxRsPsk(res: []u8, nonce: []u8, out: mut []u8): int {
    r := FxRsSecret(res)
    var p := ResumptionPsk(&r, nonce)
    (mut out[0..32]).CopyFrom(p.Bytes())
    p.Wipe()
    return 32
}

/// FxRsSchedule writes the early, handshake and master secrets of a
/// handshake resuming psk with the (EC)DHE secret shared.
export FxRsSchedule(psk: []u8, shared: []u8, out: mut []u8): int {
    var s := Schedule.WithPsk(crypto.HashKind.Sha256, psk)
    s.DeriveHandshake(shared)
    s.DeriveMaster()
    (mut out[0..32]).CopyFrom(s.early.Bytes())
    (mut out[32..64]).CopyFrom(s.handshake.Bytes())
    (mut out[64..96]).CopyFrom(s.master.Bytes())
    s.Wipe()
    return 96
}

/// FxRsBinder copies the first ClientHello msg, whose pre_shared_key
/// offers one identity and ends the message, to out and fills its binder
/// for psk as a client does.
export FxRsBinder(psk: []u8, msg: []u8, out: mut []u8): int {
    (mut out[0..msg.Len()]).CopyFrom(msg)
    var s := Schedule.WithPsk(crypto.HashKind.Sha256, psk)
    t := Transcript.New()
    FillBinder(&t, &s.early, mut out[0..msg.Len()])
    s.Wipe()
    return msg.Len()
}

/// FxRsVerify checks the first binder of the first ClientHello msg for
/// psk as a server does: "ok", or "err alert <code>".
export FxRsVerify(a: &Arena, psk: []u8, msg: []u8): OutOfMemory!str from a {
    var alert: u8 = 0
    FxRsVerifyOf(mut alert, psk, msg) else {
        return try a.Fmt("err alert {c}", (c: alert))
    }
    return "ok"
}

FxRsVerifyOf(alert: mut u8, psk: []u8, msg: []u8): Protocol!void {
    ch := try ParseClientHello(msg[4..])
    data := try FindExt(ch.exts, ExtPreSharedKey) else {
        fail Protocol
    }
    offer := try ParsePskOffer(data)
    var c := Cursor.New(offer.binders)
    binder := try c.Vec8(32, 255)
    var s := Schedule.WithPsk(crypto.HashKind.Sha256, psk)
    t := Transcript.New()
    CheckBinder(alert, &t, &s.early, msg, offer.binders, binder) else e {
        s.Wipe()
        fail e
    }
    s.Wipe()
}

/// FxRsTicket reads the NewSessionTicket msg as a client that keeps
/// tickets of the session with resumption master secret res (SHA-256,
/// TLS_AES_128_GCM_SHA256), in records of piece bytes: "ok <psk> <ticket>
/// <age_add> <lifetime seconds left>", "none" when nothing is kept, or
/// "err alert <code>".
export FxRsTicket(a: &Arena, io: Io, res: []u8, piece: int, msg: []u8): OutOfMemory!str from a {
    var rd := ReadHalf.New()
    var r := Resumption.New()
    r.keep = true
    r.secret = FxRsSecret(res)
    r.until = time.Wall(io).UnixNanos() + 1_000_000_000_000_000
    rd.Keep(&r)
    sh := Mutex[Shared].New(Shared(fault: none, owe: false, notified: false, rshut: false, wshut: false, down: false,
        writing: false))
    var at := 0
    for at < msg.Len() {
        k := if msg.Len() - at < piece { msg.Len() - at } else { piece }
        (mut rd.plain[0..k]).CopyFrom(msg[at..at + k])
        var alert: u8 = 0
        rd.PostHandshake(&sh, io, k, mut alert) else {
            _ = sh.Into()
            return try a.Fmt("err alert {c}", (c: alert))
        }
        at += k
    }
    _ = sh.Into()
    if !rd.has_session {
        return "none"
    }
    s := &rd.session
    left := (s.until - time.Wall(io).UnixNanos() + 500_000_000) / 1_000_000_000
    return try a.Fmt("ok {p} {t} {g} {l}", (p: try FxRsHex(a, s.psk[0..32]), t: try FxRsHex(a, s.ticket[0..s.ticket_len]),
        g: s.age_add, l: left))
}

const FxRsDigits: str = "0123456789abcdef"

FxRsHex(a: &Arena, b: []u8): OutOfMemory!str from a {
    out := try a.Slice[u8](2 * b.Len())
    d := FxRsDigits.AsBytes()
    for i in 0..b.Len() {
        out[2 * i] = d[int(b[i] >> 4)]
        out[2 * i + 1] = d[int(b[i] & 15)]
    }
    return str.From(out[..]).Must()
}
`

// tlsResumeDriver answers one record a line: "res <master> <hash>", "psk
// <res> <nonce>", "sched <psk> <shared>", "binder <psk> <msg>", "verify
// <psk> <msg>", "nst <res> <piece> <msg>".
const tlsResumeDriver = `import std.tls

Nib(c: u8): u8 {
    if c >= b'a' {
        return c - 87
    }
    return c - 48
}

Unhex(a: &Arena, s: str): OutOfMemory![]u8 from a {
    b := s.AsBytes()
    out := try a.Slice[u8](b.Len() / 2)
    for i in 0..out.Len() {
        out[i] = (Nib(b[2 * i]) << 4) | Nib(b[2 * i + 1])
    }
    return out[..]
}

Field(parts: &List[str], i: int): str {
    if i < parts.Len() {
        return parts[i]
    }
    return ""
}

Case(a: &Arena, io: Io, line: str into a): OutOfMemory!str from a {
    var parts := List[str].New(a)
    for p in line.Split(" ") {
        try parts.Push(p)
    }
    op := Field(&parts, 0)
    out := try a.Slice[u8](4096)
    if op == "res" {
        n := tls.FxRsResMaster(try Unhex(a, Field(&parts, 1)), try Unhex(a, Field(&parts, 2)), mut out[..])
        return try a.Fmt("ok {h}", (h: try tls.FxRsHex(a, out[0..n])))
    }
    if op == "psk" {
        n := tls.FxRsPsk(try Unhex(a, Field(&parts, 1)), try Unhex(a, Field(&parts, 2)), mut out[..])
        return try a.Fmt("ok {h}", (h: try tls.FxRsHex(a, out[0..n])))
    }
    if op == "sched" {
        n := tls.FxRsSchedule(try Unhex(a, Field(&parts, 1)), try Unhex(a, Field(&parts, 2)), mut out[..])
        return try a.Fmt("ok {h}", (h: try tls.FxRsHex(a, out[0..n])))
    }
    if op == "binder" {
        n := tls.FxRsBinder(try Unhex(a, Field(&parts, 1)), try Unhex(a, Field(&parts, 2)), mut out[..])
        return try a.Fmt("ok {h}", (h: try tls.FxRsHex(a, out[0..n])))
    }
    if op == "verify" {
        return try tls.FxRsVerify(a, try Unhex(a, Field(&parts, 1)), try Unhex(a, Field(&parts, 2)))
    }
    if op == "nst" {
        piece := Cast[int](Field(&parts, 2).ParseInt() else { 1 })
        return try tls.FxRsTicket(a, io, try Unhex(a, Field(&parts, 1)), piece, try Unhex(a, Field(&parts, 3)))
    }
    return "err unknown op"
}

export Main(sys: &System): ReadError|WriteError|OutOfMemory!void {
    var r := sys.Stdin()
    var out := sys.Stdout()
    var lines := try Arena.New(sys.heap)
    defer lines.Free()
    big := try lines.Slice[u8](1 << 16)
    var arena := try Arena.New(sys.heap)
    defer arena.Free()
    for {
        var n := 0
        for n < big.Len() {
            k := try r.Until(0x0A, mut big[n..])
            if k == 0 {
                break
            }
            n += k
            if big[n - 1] == 0x0A {
                break
            }
        }
        if n == 0 {
            break
        }
        if big[n - 1] == 0x0A {
            n -= 1
        }
        if n > 0 && big[n - 1] == 0x0D {
            n -= 1
        }
        text := str.From(big[0..n]) else {
            fail ReadError
        }
        line := try arena.Dup(text)
        try out.Str(try Case(&arena, sys.io, line))
        try out.Str("\n")
        try out.Flush()
        arena.Reset()
    }
    try out.Flush()
}
`

// tlsResumeBuild builds src as main.mk over a copy of std with the
// resumption fixture (and extra) in mode, in a fresh directory; a missing
// toolchain skips the test.
func tlsResumeBuild(t *testing.T, kind, mode, src string, extra map[string]string) string {
	t.Helper()
	dir, err := packageTempDir("mk-tls-resume-" + kind + "-" + mode)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	fx := map[string]string{"tls/tests_resumefx.mk": tlsResumeFixture}
	for k, v := range extra {
		fx[k] = v
	}
	stdDir := tlsStdDir(t, dir, fx)
	if err := os.WriteFile(filepath.Join(dir, "main.mk"), []byte(src), 0o644); err != nil {
		t.Fatal(err)
	}
	exe := filepath.Join(dir, "main")
	if runtime.GOOS == "windows" {
		exe += ".exe"
	}
	args := []string{"build"}
	if mode == "release" {
		args = append(args, "--release")
	}
	args = append(args, "-o", exe, "main.mk")
	out, status := mkCmd(t, dir, stdDir, args...)
	os.RemoveAll(stdDir)
	if strings.Contains(out, "no usable LLVM") {
		t.Skipf("needs the LLVM toolchain: %s", out)
	}
	if status != 0 {
		t.Fatalf("mk build of the resumption %s (%s): exit %d\n%s", kind, mode, status, out)
	}
	return exe
}

var tlsResumeBuilt struct {
	sync.Mutex
	exe map[string]string
}

// tlsResumeExe is tlsResumeBuild once per kind and mode per test binary.
func tlsResumeExe(t *testing.T, kind, mode, src string) string {
	t.Helper()
	tlsResumeBuilt.Lock()
	defer tlsResumeBuilt.Unlock()
	if tlsResumeBuilt.exe == nil {
		tlsResumeBuilt.exe = map[string]string{}
	}
	if exe, ok := tlsResumeBuilt.exe[kind+"/"+mode]; ok {
		return exe
	}
	exe := tlsResumeBuild(t, kind, mode, src, nil)
	tlsResumeBuilt.exe[kind+"/"+mode] = exe
	return exe
}

// tlsResumeStep is the first step of steps whose role is role and whose
// action starts with prefix.
func tlsResumeStep(t *testing.T, steps []tlsTraceStep, role, prefix string) *tlsTraceStep {
	t.Helper()
	for i := range steps {
		if steps[i].role == role && strings.HasPrefix(steps[i].action, prefix) && len(steps[i].fields) > 0 {
			return &steps[i]
		}
	}
	t.Fatalf("no %s step %q in the trace", role, prefix)
	return nil
}

// tlsResumeTicketOf splits a NewSessionTicket message into its fields.
func tlsResumeTicketOf(t *testing.T, m []byte) (lifetime, ageAdd uint32, nonce, ticket []byte) {
	t.Helper()
	b := m[4:]
	lifetime = uint32(b[0])<<24 | uint32(b[1])<<16 | uint32(b[2])<<8 | uint32(b[3])
	ageAdd = uint32(b[4])<<24 | uint32(b[5])<<16 | uint32(b[6])<<8 | uint32(b[7])
	nl := int(b[8])
	nonce = b[9 : 9+nl]
	tl := int(b[9+nl])<<8 | int(b[10+nl])
	ticket = b[11+nl : 11+nl+tl]
	return
}

// TestStdTls_ResumeRFC8448 checks the resumption of RFC 8448 section 4 from
// the session of section 3: the resumption master secret and the PSK of the
// section 3 ticket, the PSK key schedule, the binder a client writes into
// the section 4 ClientHello and a server's check of it (a flipped bit of the
// binder or of the ticket is decrypt_error), and the client keeping the
// section 3 ticket however its records cut it.
func TestStdTls_ResumeRFC8448(t *testing.T) {
	s3 := tlsTrace(t, "3.  Simple 1-RTT Handshake", "4.  Resumed 0-RTT Handshake")
	s4 := tlsTrace(t, "4.  Resumed 0-RTT Handshake", "5.  HelloRetryRequest")
	resStep := tlsResumeStep(t, s3, "client", `derive secret "tls13 res master"`)
	res := resStep.field("expanded")
	pskStep := tlsResumeStep(t, s3, "server", `generate resumption secret "tls13 resumption"`)
	psk := pskStep.field("expanded")
	nst := tlsResumeStep(t, s3, "server", "construct a NewSessionTicket").fields[0].b
	lifetime, ageAdd, nonce, ticket := tlsResumeTicketOf(t, nst)
	if !bytes.Equal(nonce, pskStep.field("hash")) || !bytes.Equal(pskStep.field("PRK"), res) {
		t.Fatalf("the trace's resumption step does not take the ticket's nonce %x and the res master %x", nonce, res)
	}
	early := tlsResumeStep(t, s4, "client", `extract secret "early"`)
	if !bytes.Equal(early.field("IKM"), psk) {
		t.Fatalf("section 4's early secret is not over section 3's PSK")
	}
	binderStep := tlsResumeStep(t, s4, "client", "calculate PSK binder")
	prefix := binderStep.field("ClientHello prefix")
	if h := sha256.Sum256(prefix); !bytes.Equal(h[:], binderStep.field("binder hash")) {
		t.Fatalf("Go's hash of the ClientHello prefix %x, trace %x", h, binderStep.field("binder hash"))
	}
	hello := tlsResumeStep(t, s4, "client", "send handshake record").field("payload")
	if !bytes.HasPrefix(hello, prefix) || !bytes.HasSuffix(hello, binderStep.field("finished")) {
		t.Fatalf("the sent ClientHello is not the prefix and the binder")
	}
	if !bytes.Contains(hello, ticket) {
		t.Fatalf("the section 4 ClientHello does not offer the section 3 ticket")
	}
	hsStep := tlsResumeStep(t, s4, "server", `extract secret "handshake"`)
	masterStep := tlsResumeStep(t, s4, "server", `extract secret "master"`)
	zeroed := bytes.Clone(hello)
	clear(zeroed[len(zeroed)-32:])
	badBinder := bytes.Clone(hello)
	badBinder[len(badBinder)-1] ^= 1
	badTicket := bytes.Clone(hello)
	at := bytes.Index(badTicket, ticket)
	badTicket[at+5] ^= 0x80
	// A binder one byte longer than the hash, the lengths patched: it
	// parses, and is decrypt_error.
	longBinder := append(bytes.Clone(hello), 0)
	tlsResumePatchLengths(longBinder, 1)

	cases := []tlsCase{
		{"section 3 res master", "res " + tlsHex(resStep.field("PRK")) + " " + tlsHex(resStep.field("hash")), "ok " + tlsHex(res)},
		{"section 3 resumption PSK", "psk " + tlsHex(res) + " " + tlsHex(nonce), "ok " + tlsHex(psk)},
		{"section 4 PSK schedule", "sched " + tlsHex(psk) + " " + tlsHex(hsStep.field("IKM")), "ok " + tlsHex(early.field("secret")) + tlsHex(hsStep.field("secret")) + tlsHex(masterStep.field("secret"))},
		{"section 4 binder written", "binder " + tlsHex(psk) + " " + tlsHex(zeroed), "ok " + tlsHex(hello)},
		{"section 4 binder checked", "verify " + tlsHex(psk) + " " + tlsHex(hello), "ok"},
		{"section 4 binder bit flipped", "verify " + tlsHex(psk) + " " + tlsHex(badBinder), "err alert 51"},
		{"section 4 ticket bit flipped", "verify " + tlsHex(psk) + " " + tlsHex(badTicket), "err alert 51"},
		{"section 4 binder one byte long", "verify " + tlsHex(psk) + " " + tlsHex(longBinder), "err alert 51"},
		{"section 4 wrong PSK", "verify " + tlsHex(res) + " " + tlsHex(hello), "err alert 51"},
	}
	want := fmt.Sprintf("ok %s %s %d %d", tlsHex(psk), tlsHex(ticket), ageAdd, lifetime)
	for _, piece := range []int{1, 2, 7, 13, 64, len(nst)} {
		cases = append(cases, tlsCase{fmt.Sprintf("section 3 ticket kept, records of %d bytes", piece), fmt.Sprintf("nst %s %d %s", tlsHex(res), piece, tlsHex(nst)), want})
	}
	// A ticket_lifetime of 0 keeps nothing (RFC 8446 4.6.1).
	dead := bytes.Clone(nst)
	clear(dead[4:8])
	cases = append(cases, tlsCase{"lifetime 0 keeps nothing", "nst " + tlsHex(res) + " 5 " + tlsHex(dead), "none"})
	// A lifetime past 7 days is kept for 7 days.
	long := bytes.Clone(nst)
	copy(long[4:8], []byte{0xff, 0xff, 0xff, 0xff})
	cases = append(cases, tlsCase{"lifetime capped at 7 days", "nst " + tlsHex(res) + " 9 " + tlsHex(long), fmt.Sprintf("ok %s %s %d %d", tlsHex(psk), tlsHex(ticket), ageAdd, 604800)})
	// An extension block that does not fit is decode_error.
	bad := bytes.Clone(nst)
	bad[len(bad)-9]++
	cases = append(cases, tlsCase{"malformed ticket", "nst " + tlsHex(res) + " 3 " + tlsHex(bad), "err alert 50"})
	for _, mode := range tlsModes {
		exe := tlsResumeExe(t, "rfc", mode, tlsResumeDriver)
		var in strings.Builder
		for _, c := range cases {
			in.WriteString(c.record + "\n")
		}
		r := runNative(t, exe, in.String())
		if r.code != 0 {
			t.Fatalf("driver (%s) exit %d: %s %s", mode, r.code, r.stdout, r.stderr)
		}
		got := strings.Split(strings.TrimSpace(strings.ReplaceAll(r.stdout, "\r\n", "\n")), "\n")
		if len(got) != len(cases) {
			t.Fatalf("driver (%s): %d answers for %d cases: %s", mode, len(got), len(cases), r.stdout)
		}
		for i, c := range cases {
			if got[i] != c.want {
				t.Errorf("%s (%s):\n got %s\nwant %s", c.name, mode, got[i], c.want)
			}
		}
	}
}

// tlsResumePatchLengths adds d to the lengths that enclose the last binder
// of the ClientHello m: the binder's own, the binders list's, the
// pre_shared_key extension's, the extension block's and the message's.
func tlsResumePatchLengths(m []byte, d int) {
	// From the end: binder (1-byte length), binders list (2), extension
	// data (2), the extension block (2 after the compression methods),
	// the message (3).
	sid := int(m[38])
	at := 39 + sid
	suites := int(m[at])<<8 | int(m[at+1])
	at += 2 + suites
	at += 1 + int(m[at])
	add16 := func(i int) {
		v := int(m[i])<<8 | int(m[i+1]) + d
		m[i], m[i+1] = byte(v>>8), byte(v)
	}
	add16(at)
	ext := at + 2
	for ext < len(m) {
		ty := int(m[ext])<<8 | int(m[ext+1])
		n := int(m[ext+2])<<8 | int(m[ext+3])
		if ty == 41 {
			add16(ext + 2)
			ids := int(m[ext+4])<<8 | int(m[ext+5])
			b := ext + 6 + ids
			add16(b)
			m[b+2] = byte(int(m[b+2]) + d)
			break
		}
		ext += 4 + n
	}
	n := int(m[1])<<16 | int(m[2])<<8 | int(m[3]) + d
	m[1], m[2], m[3] = byte(n>>16), byte(n>>8), byte(n)
}

// tlsResumeBlocks are the Mk test blocks of TestStdTls_ResumeBlocks, every
// name starting "TLS-RESUME".
const tlsResumeBlocks = `// Fixture of TestStdTls_ResumeBlocks: session resumption end to end.

import std.crypto
import std.encoding
import std.net
import std.time
import std.x509

const RsLeafPem: str = "@LEAF@"
const RsKeyPem: str = "@KEY@"
const RsRootPem: str = "@ROOT@"

// RsOut is one connection: whether each side resumed and failed, the
// alert the client read, whether "ping" echoed, and the session the
// client kept.
struct RsOut {
    client_resumed: bool
    server_resumed: bool
    client_ok: bool
    server_ok: bool
    echoed: bool
    has_session: bool
    session: Session
}

RsOut.New(): RsOut {
    return RsOut(client_resumed: false, server_resumed: false, client_ok: false, server_ok: false, echoed: false,
        has_session: false, session: Session.Empty())
}

// RsServe accepts one connection under c and echoes four bytes.
RsServe(h: &Heap, io: Io, l: &net.Listener, c: &Config, ok: mut bool, resumed: mut bool) {
    st := l.Accept(io) else {
        return
    }
    conn := st.Conn()
    t := Server(h, io, conn, c) else {
        conn.Abandon()
        return
    }
    *resumed = t.Resumed()
    var buf: [4]u8 = [0; 4]
    var got := 0
    for got < 4 {
        k := t.Read(io, mut buf[got..]) else {
            break
        }
        if k == 0 {
            break
        }
        got += k
    }
    if got == 4 {
        t.WriteAll(io, buf[..]) else {
            got = 0
        }
    }
    *ok = got == 4
    t.Close(io) else {
        t.Abandon()
    }
}

// RsDial runs a client under c with suites over a connection to addr,
// sends "ping", reads it back and keeps the session.
RsDial(h: &Heap, io: Io, addr: str, c: &Config, suites: []u16, out: mut RsOut): bool {
    stream := net.Dial(io, addr) else {
        return false
    }
    conn := stream.Conn()
    t := ClientWith(h, io, conn, c, "localhost", suites) else {
        conn.Abandon()
        return true
    }
    out.client_resumed = t.Resumed()
    t.WriteAll(io, "ping".AsBytes()) else {
        t.Abandon()
        return true
    }
    var back: [4]u8 = [0; 4]
    var got := 0
    for got < 4 {
        k := t.Read(io, mut back[got..]) else {
            break
        }
        if k == 0 {
            break
        }
        got += k
    }
    out.echoed = got == 4 && back[0] == b'p' && back[3] == b'g'
    out.client_ok = true
    kept := t.Session(io) else { none }
    if s := kept {
        out.session = s
        out.has_session = true
    }
    t.Close(io) else {
        t.Abandon()
    }
    return true
}

// RsCase runs one connection of a client under cc against a server under
// sc over loopback.
RsCase(sys: &System, sc: &Config, cc: &Config, suites: []u16): Error!RsOut {
    io := sys.io
    l := try net.Listen(io, "127.0.0.1:0")
    defer l.Close()
    addr := try sys.arena.Fmt("127.0.0.1:{p}", (p: l.Port()))
    var out := RsOut.New()
    var sok := false
    var sres := false
    scope s := io.Scope() {
        s.go RsServe(sys.heap, io, &l, sc, mut sok, mut sres)
        if !RsDial(sys.heap, io, addr, cc, suites, mut out) {
            s.Cancel()
        }
    }
    out.server_ok = sok
    out.server_resumed = sres
    return out
}

// RsHelloOf writes a first ClientHello offering s for host into out, with
// psk_key_exchange_modes when modes, and its binder filled; returns its
// length.
RsHelloOf(io: Io, s: &Session, modes: bool, out: mut []u8): Error!int {
    var shares := Shares(x25519: [0; 32], x25519_pub: [0; 32], p256: none, p256_pub: [0; 65])
    try crypto.Random(io, mut shares.x25519[..])
    shares.x25519_pub = crypto.X25519(&shares.x25519, &X25519Base)
    var m := Hello(suites: ClientSuites[..], random: [0; 32], sid: [0; 32], sni: "localhost", alpn: [], group: GroupX25519,
        cookie: b"")
    try crypto.Random(io, mut m.random[..])
    hl := HashLen(SuiteHash(s.suite))
    var w := Out.New(out)
    WriteHelloPsk(mut w, &m, &shares, false, b"", modes, s.ticket[0..s.ticket_len], 0, hl)
    var sched := Schedule.WithPsk(SuiteHash(s.suite), s.psk[0..hl])
    t := Transcript.New()
    FillBinder(&t, &sched.early, mut w.b[0..w.at])
    sched.Wipe()
    shares.Wipe()
    return w.at
}

// RsRaw sends the ClientHello hello in one plaintext record to a server
// under sc over loopback and returns the first record the server answers
// with: its type and, for an alert, its description.
RsRaw(sys: &System, sc: &Config, hello: []u8): Error!(ty: u8, code: u8, server_ok: bool) {
    io := sys.io
    l := try net.Listen(io, "127.0.0.1:0")
    defer l.Close()
    addr := try sys.arena.Fmt("127.0.0.1:{p}", (p: l.Port()))
    var ty: u8 = 0
    var code: u8 = 0
    var sok := false
    var sres := false
    scope s := io.Scope() {
        s.go RsServe(sys.heap, io, &l, sc, mut sok, mut sres)
        if !RsRawDial(io, addr, hello, mut ty, mut code) {
            s.Cancel()
        }
    }
    return (ty: ty, code: code, server_ok: sok)
}

// RsRawDial is RsRaw's client: false when the dial failed.
RsRawDial(io: Io, addr: str, hello: []u8, ty: mut u8, code: mut u8): bool {
    stream := net.Dial(io, addr) else {
        return false
    }
    conn := stream.Conn()
    var rec: [5]u8 = [22, 3, 1, 0, 0]
    rec[3] = Trunc[u8](hello.Len() >> 8)
    rec[4] = Trunc[u8](hello.Len())
    conn.WriteAll(io, rec[..]) else {}
    conn.WriteAll(io, hello) else {}
    var head: [7]u8 = [0; 7]
    var got := 0
    for got < 7 {
        k := conn.Read(io, mut head[got..]) else {
            break
        }
        if k == 0 {
            break
        }
        got += k
    }
    *ty = head[0]
    *code = head[6]
    conn.Abandon()
    return true
}

test "TLS-RESUME: a full handshake, then resumed ones on each new ticket, on each suite" (sys: &System) {
    io := sys.io
    a := sys.arena
    certs := try x509.ParsePem(a, RsLeafPem)
    blocks := try encoding.ParsePem(a, RsKeyPem)
    key := try crypto.ParsePrivateKey(blocks[0].der)
    roots := try x509.ParsePem(a, RsRootPem)
    chain := certs.Done()
    ids: [1]Identity = [Identity(chain: chain[..], key: &key)]
    rs := roots.Done()
    pool := x509.Pool.New(rs[..])
    var tk := try TicketKey.New(io)
    var sc := DefaultConfig
    sc.identities = ids[..]
    sc.tickets = some(&tk)
    var cc := DefaultConfig
    cc.roots = some(&pool)
    cc.resume = true
    all: [3]u16 = [0x1301, 0x1302, 0x1303]
    for code in all {
        suites: [1]u16 = [code]
        r1 := try RsCase(sys, &sc, &cc, suites[..])
        Assert(r1.client_ok && r1.server_ok && r1.echoed)
        Assert(!r1.client_resumed && !r1.server_resumed)
        Assert(r1.has_session)
        Assert(SuiteCode(r1.session.suite) == code)
        var c2 := cc
        c2.session = some(&r1.session)
        r2 := try RsCase(sys, &sc, &c2, suites[..])
        Assert(r2.client_ok && r2.server_ok && r2.echoed)
        Assert(r2.client_resumed && r2.server_resumed)
        // A resumed connection gets a ticket of its own, which resumes too.
        Assert(r2.has_session)
        Assert(!crypto.Equal(r2.session.ticket[0..r2.session.ticket_len], r1.session.ticket[0..r1.session.ticket_len]))
        var c3 := cc
        c3.session = some(&r2.session)
        r3 := try RsCase(sys, &sc, &c3, suites[..])
        Assert(r3.client_ok && r3.server_ok && r3.echoed)
        Assert(r3.client_resumed && r3.server_resumed)
        // The first session resumes again too: a ticket is not single use.
        r4 := try RsCase(sys, &sc, &c2, suites[..])
        Assert(r4.client_resumed && r4.server_resumed && r4.echoed)
    }
    tk.Wipe()
}

test "TLS-RESUME: resumption is off unless both sides ask: no ticket, no offer, a full handshake" (sys: &System) {
    io := sys.io
    a := sys.arena
    certs := try x509.ParsePem(a, RsLeafPem)
    blocks := try encoding.ParsePem(a, RsKeyPem)
    key := try crypto.ParsePrivateKey(blocks[0].der)
    roots := try x509.ParsePem(a, RsRootPem)
    chain := certs.Done()
    ids: [1]Identity = [Identity(chain: chain[..], key: &key)]
    rs := roots.Done()
    pool := x509.Pool.New(rs[..])
    var tk := try TicketKey.New(io)
    var sc := DefaultConfig
    sc.identities = ids[..]
    sc.tickets = some(&tk)
    var plain := DefaultConfig
    plain.identities = ids[..]
    var cc := DefaultConfig
    cc.roots = some(&pool)
    cc.resume = true
    // A client without resume sends no psk_key_exchange_modes: the server
    // issues no ticket (RFC 8446 4.2.9) and the client keeps none.
    var off := DefaultConfig
    off.roots = some(&pool)
    r1 := try RsCase(sys, &sc, &off, ClientSuites[..])
    Assert(r1.client_ok && r1.server_ok && r1.echoed && !r1.has_session && !r1.client_resumed)
    // A server without a ticket key issues none.
    r2 := try RsCase(sys, &plain, &cc, ClientSuites[..])
    Assert(r2.client_ok && r2.server_ok && r2.echoed && !r2.has_session && !r2.server_resumed)
    // A session offered to a server without a ticket key: a full
    // handshake.
    r3 := try RsCase(sys, &sc, &cc, ClientSuites[..])
    Assert(r3.has_session)
    var c4 := cc
    c4.session = some(&r3.session)
    r4 := try RsCase(sys, &plain, &c4, ClientSuites[..])
    Assert(r4.client_ok && r4.server_ok && r4.echoed && !r4.client_resumed && !r4.server_resumed)
    // A client with a session but resume off does not offer it.
    var c5 := off
    c5.session = some(&r3.session)
    r5 := try RsCase(sys, &sc, &c5, ClientSuites[..])
    Assert(r5.echoed && !r5.client_resumed && !r5.server_resumed && !r5.has_session)
    tk.Wipe()
}

test "TLS-RESUME: an unknown, foreign, corrupt or expired ticket falls back to a full handshake" (sys: &System) {
    io := sys.io
    a := sys.arena
    certs := try x509.ParsePem(a, RsLeafPem)
    blocks := try encoding.ParsePem(a, RsKeyPem)
    key := try crypto.ParsePrivateKey(blocks[0].der)
    roots := try x509.ParsePem(a, RsRootPem)
    chain := certs.Done()
    ids: [1]Identity = [Identity(chain: chain[..], key: &key)]
    rs := roots.Done()
    pool := x509.Pool.New(rs[..])
    var tk := try TicketKey.New(io)
    var other := try TicketKey.New(io)
    var sc := DefaultConfig
    sc.identities = ids[..]
    sc.tickets = some(&tk)
    var sc2 := sc
    sc2.tickets = some(&other)
    var cc := DefaultConfig
    cc.roots = some(&pool)
    cc.resume = true
    r1 := try RsCase(sys, &sc, &cc, ClientSuites[..])
    Assert(r1.has_session)
    // Another server's key: unknown, a full handshake, and a new ticket.
    var c2 := cc
    c2.session = some(&r1.session)
    r2 := try RsCase(sys, &sc2, &c2, ClientSuites[..])
    Assert(r2.client_ok && r2.server_ok && r2.echoed && !r2.client_resumed && !r2.server_resumed && r2.has_session)
    // A corrupt ticket: a full handshake.
    var bad := r1.session
    bad.ticket[bad.ticket_len / 2] = bad.ticket[bad.ticket_len / 2] ^ 1
    var c3 := cc
    c3.session = some(&bad)
    r3 := try RsCase(sys, &sc, &c3, ClientSuites[..])
    Assert(r3.echoed && !r3.client_resumed && !r3.server_resumed)
    // A ticket the server sealed 8 days ago is past its 7-day lifetime: the
    // server takes it as unknown. One of 6 days resumes.
    now := time.Wall(io).UnixNanos() / 1_000_000
    days: [2]i64 = [8, 6]
    for d in days {
        hl := HashLen(SuiteHash(r1.session.suite))
        var st := TicketState(suite: r1.session.suite, issued: now - d * 86_400_000, age_add: 7, psk: Secret(kind: SuiteHash(r1.session.suite), b: [0; 48]))
        (mut st.psk.b[0..hl]).CopyFrom(r1.session.psk[0..hl])
        var nonce: [12]u8 = [0; 12]
        try crypto.Random(io, mut nonce[..])
        var aged := r1.session
        aged.ticket_len = SealTicket(&tk, &nonce, &st, mut aged.ticket[..])
        var c4 := cc
        c4.session = some(&aged)
        r4 := try RsCase(sys, &sc, &c4, ClientSuites[..])
        Assert(r4.echoed && r4.client_resumed == (d == 6) && r4.server_resumed == (d == 6))
    }
    // A session the client holds past its end is not offered.
    var stale := r1.session
    stale.until = time.Wall(io).UnixNanos() - 1
    Assert(!stale.Offerable("localhost", time.Wall(io).UnixNanos()))
    var c5 := cc
    c5.session = some(&stale)
    r5 := try RsCase(sys, &sc, &c5, ClientSuites[..])
    Assert(r5.echoed && !r5.client_resumed && !r5.server_resumed)
    // Nor for another host, nor once wiped.
    Assert(r1.session.Offerable("localhost", time.Wall(io).UnixNanos()))
    Assert(!r1.session.Offerable("example.test", time.Wall(io).UnixNanos()))
    Assert(!r1.session.Offerable("localhost.", time.Wall(io).UnixNanos()))
    var gone := r1.session
    gone.Wipe()
    Assert(!gone.Offerable("localhost", time.Wall(io).UnixNanos()))
    // A SHA-384 session offered beside SHA-256 suites only is not offered;
    // with the server choosing a SHA-256 suite it is not taken.
    s384: [1]u16 = [0x1302]
    r6 := try RsCase(sys, &sc, &cc, s384[..])
    Assert(r6.has_session && SuiteHash(r6.session.suite) == crypto.HashKind.Sha384)
    var c7 := cc
    c7.session = some(&r6.session)
    s256: [2]u16 = [0x1301, 0x1303]
    r7 := try RsCase(sys, &sc, &c7, s256[..])
    Assert(r7.echoed && !r7.client_resumed && !r7.server_resumed)
    both: [2]u16 = [0x1301, 0x1302]
    r8 := try RsCase(sys, &sc, &c7, both[..])
    Assert(r8.echoed && !r8.client_resumed && !r8.server_resumed)
    tk.Wipe()
    other.Wipe()
}

test "TLS-RESUME: a server refuses a tampered binder with decrypt_error and takes a good one" (sys: &System) {
    io := sys.io
    a := sys.arena
    certs := try x509.ParsePem(a, RsLeafPem)
    blocks := try encoding.ParsePem(a, RsKeyPem)
    key := try crypto.ParsePrivateKey(blocks[0].der)
    roots := try x509.ParsePem(a, RsRootPem)
    chain := certs.Done()
    ids: [1]Identity = [Identity(chain: chain[..], key: &key)]
    rs := roots.Done()
    pool := x509.Pool.New(rs[..])
    var tk := try TicketKey.New(io)
    var sc := DefaultConfig
    sc.identities = ids[..]
    sc.tickets = some(&tk)
    var cc := DefaultConfig
    cc.roots = some(&pool)
    cc.resume = true
    r1 := try RsCase(sys, &sc, &cc, ClientSuites[..])
    Assert(r1.has_session)
    hello := try a.Slice[u8](4096)
    n := try RsHelloOf(io, &r1.session, true, mut hello[..])
    // The good binder: a ServerHello (a handshake record).
    good := try RsRaw(sys, &sc, hello[0..n])
    Assert(good.ty == 22)
    // Each bit of the binder's last byte, and its first byte: decrypt_error.
    masks: [8]u8 = [1, 2, 4, 8, 16, 32, 64, 128]
    for mask in masks {
        hello[n - 1] = hello[n - 1] ^ mask
        r := try RsRaw(sys, &sc, hello[0..n])
        Assert(r.ty == 21 && r.code == 51 && !r.server_ok)
        hello[n - 1] = hello[n - 1] ^ mask
    }
    hl := HashLen(SuiteHash(r1.session.suite))
    hello[n - hl] = hello[n - hl] ^ 0x80
    r2 := try RsRaw(sys, &sc, hello[0..n])
    Assert(r2.ty == 21 && r2.code == 51)
    hello[n - hl] = hello[n - hl] ^ 0x80
    // The obfuscated age is in what the binder covers: decrypt_error.
    at := n - hl - 3 - 4
    hello[at] = hello[at] ^ 1
    r3 := try RsRaw(sys, &sc, hello[0..n])
    Assert(r3.ty == 21 && r3.code == 51)
    hello[at] = hello[at] ^ 1
    // A ClientHello without psk_key_exchange_modes: the PSK is not taken,
    // the handshake goes on in full.
    m := try RsHelloOf(io, &r1.session, false, mut hello[..])
    r4 := try RsRaw(sys, &sc, hello[0..m])
    Assert(r4.ty == 22)
    // A server without a ticket key ignores pre_shared_key and its binder.
    var plain := DefaultConfig
    plain.identities = ids[..]
    k := try RsHelloOf(io, &r1.session, true, mut hello[..])
    hello[k - 1] = hello[k - 1] ^ 1
    r5 := try RsRaw(sys, &plain, hello[0..k])
    Assert(r5.ty == 22)
    tk.Wipe()
}

test "TLS-RESUME: a client checks the server's pre_shared_key" (sys: &System) {
    suites: [3]u16 = [0x1301, 0x1302, 0x1303]
    var m := Hello(suites: suites[..], random: [0; 32], sid: [5; 32], sni: "localhost", alpn: [], group: GroupX25519,
        cookie: b"")
    // A ServerHello with supported_versions, key_share and pre_shared_key
    // selecting identity sel.
    var buf: [200]u8 = [0; 200]
    sels: [3]u16 = [0, 1, 7]
    for sel in sels {
        var w := Out.New(mut buf[..])
        w.U16(ExtSupportedVersions)
        w.U16(2)
        w.U16(WireTls13)
        w.U16(ExtKeyShare)
        w.U16(36)
        w.U16(GroupX25519)
        w.U16(32)
        for _ in 0..32 {
            w.U8(9)
        }
        w.U16(ExtPreSharedKey)
        w.U16(2)
        w.U16(sel)
        rnd: [32]u8 = [1; 32]
        sh := ServerHello(version: WireTls12, random: rnd[..], legacy_id: m.sid[..], suite: 0x1301, compression: 0,
            has_exts: true, exts: w.b[0..w.at])
        var alert: u8 = 0
        // Offered: identity 0 is the only one there is.
        r := CheckServerHelloPsk(mut alert, &sh, &m, false, false, true) else {
            Assert(sel != 0 && alert == AlertIllegalParameter)
            continue
        }
        Assert(sel == 0 && r.psk)
        // Not offered: pre_shared_key was not asked for.
        var alert2: u8 = 0
        _ = CheckServerHelloPsk(mut alert2, &sh, &m, false, false, false) else {
            Assert(alert2 == AlertUnsupportedExtension)
            continue
        }
        Assert(false)
    }
}
`

// tlsResumeBlocksFixture is tlsResumeBlocks with the loopback bench's
// certificates and key.
func tlsResumeBlocksFixture(t *testing.T) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("..", "tests", "bench-lanes", "std-tls", "loopback", "mk", "tls-loopback.mk"))
	if err != nil {
		t.Fatal(err)
	}
	src := tlsResumeBlocks
	for _, name := range []string{"Leaf", "Key", "Root"} {
		m := regexp.MustCompile(`(?m)^const ` + name + `Pem: str = (".*")$`).FindSubmatch(b)
		if m == nil {
			t.Fatalf("tls-loopback.mk has no %sPem", name)
		}
		src = strings.Replace(src, `"@`+strings.ToUpper(name)+`@"`, string(m[1]), 1)
	}
	return src
}

// TestStdTls_ResumeBlocks runs the TLS-RESUME blocks through mk test in dev
// and release.
func TestStdTls_ResumeBlocks(t *testing.T) {
	src := tlsResumeBlocksFixture(t)
	for _, mode := range []string{"dev", "release"} {
		t.Run(mode, func(t *testing.T) {
			root := t.TempDir()
			stdDir := tlsStdDir(t, root, map[string]string{"tls/tests_resumefx.mk": tlsResumeFixture, "tls/tests_resumeblocks.mk": src})
			t.Setenv("MK_CACHE", filepath.Join(root, "cache"))
			args := []string{"test", "--std=std.tls", "--run", "TLS-RESUME"}
			if mode == "release" {
				args = append(args, "--release")
			}
			out, status := mkCmd(t, root, stdDir, args...)
			if strings.Contains(out, "no usable LLVM") {
				t.Skipf("needs the LLVM toolchain: %s", out)
			}
			if status != 0 || strings.Count(out, "PASS std.tls") != 5 {
				t.Fatalf("status %d\n%s", status, out)
			}
		})
	}
}

// tlsResumeClientDriver dials argv[1] n times (argv[4]) as a client that
// keeps tickets, trusting the root in argv[2], offering the suites in
// argv[3] ("-" for the default), each time resuming the session the last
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

Run(sys: &System, a: &Arena): x509.Error|fs.Error|tls.Error|WriteError!void {
    io := sys.io
    certs := try x509.ParsePem(a, try fs.ReadText(a, io, sys.args[2]))
    roots := certs.Done()
    pool := x509.Pool.New(roots[..])
    var cfg := tls.DefaultConfig
    cfg.roots = some(&pool)
    cfg.resume = true
    var suites := List[u16].New(a)
    if sys.args[3] != "-" {
        for p in sys.args[3].Split(",") {
            try suites.Push(Cast[u16](p.ParseInt() else { 0 }))
        }
    }
    all: [3]u16 = [0x1301, 0x1303, 0x1302]
    list := suites.Done()
    offer := if list.Len() == 0 { all[..] } else { list[..] }
    n := Cast[int](sys.args[4].ParseInt() else { 2 })
    var x := tls.Session.Empty()
    var y := tls.Session.Empty()
    var have := false
    for i in 0..n {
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
        c.Close(io) else {}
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
