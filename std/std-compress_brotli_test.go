// Why: verify compress.Brotli and BrotliDecoder against RFC 7932 reference
// vectors, edge bitstreams, 1-byte streaming boundaries, bounded-memory OOM
// behavior, and arbitrary byte mutations.
//
// What: Go differential harness for Brotli, BrotliDecoder (New, NewWithLimit,
// Read, Reader, Cause), and BrotliContent, plus FuzzCompress_Brotli.
//
// How: builds an Mk test oracle (including a temporary safe ReadPortMut piece
// splitter inside an isolated std copy) and drives it over a length-prefixed
// binary pipe.

package std

import (
	"bufio"
	"encoding/binary"
	"hash/crc32"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"sync"
	"testing"
)

const brPieceShim = `// Test shim local to temporary std copy (safe Mk, zero unsafe).

import std.core

struct BrHarnessSrc {
    data: []u8
    off: int
    step: int
}

BrHarnessFill(s: mut BrHarnessSrc, io: Io, dst: mut []u8): ReadError!int {
    _ = io
    if s.off >= s.data.Len() {
        return 0
    }
    rem := s.data.Len() - s.off
    var take := if s.step < rem { s.step } else { rem }
    if dst.Len() < take {
        take = dst.Len()
    }
    (mut dst[0..take]).CopyFrom(s.data[s.off..s.off + take])
    s.off += take
    return take
}

const BrHarnessPort = core.ReadPortMut[BrHarnessSrc].New(BrHarnessFill)

export BrHarnessStream(a: &Arena, io: Io, data: []u8, in_step: int, rbuf_len: int, out_step: int, max_out: int, win_limit: int, use_wrap: bool): Error|ReadError![]u8 from a {
    var src := BrHarnessSrc(data: data, off: 0, step: in_step)
    var rbuf := try a.Slice[u8](if rbuf_len > 0 { rbuf_len } else { 1 })
    var r := (&BrHarnessPort).Reader(io, mut src, mut rbuf[..])
    var out := try a.Slice[u8](256)
    var n := 0
    var chunk := try a.Slice[u8](if out_step > 0 { out_step } else { 1 })
    if use_wrap {
        var fbuf := try a.Slice[u8](if rbuf_len > 0 { rbuf_len } else { 1 })
        var wr := try BrotliContent.wrap(a, mut r, mut fbuf[..])
        for {
            got := try wr.Read(mut chunk[..])
            if got == 0 {
                return out[0..n]
            }
            if max_out >= 0 && n + got > max_out {
                fail TooLarge
            }
            if n + got > out.Len() {
                var nc := out.Len() * 2
                for nc < n + got {
                    nc = nc * 2
                }
                next := try a.Slice[u8](nc)
                (mut next[0..n]).CopyFrom(out[0..n])
                out = next
            }
            (mut out[n..n + got]).CopyFrom(chunk[0..got])
            n += got
        }
    }
    var dec := if win_limit > 0 { BrotliDecoder.NewWithLimit(a, win_limit) } else { BrotliDecoder.New(a) }
    if err := dec.Cause() {
        fail err
    }
    for {
        got := dec.Read(mut r, mut chunk[..]) else {
            if err := dec.Cause() {
                fail err
            }
            fail Truncated
        }
        if got == 0 {
            return out[0..n]
        }
        if max_out >= 0 && n + got > max_out {
            fail TooLarge
        }
        if n + got > out.Len() {
            var nc := out.Len() * 2
            for nc < n + got {
                nc = nc * 2
            }
            next := try a.Slice[u8](nc)
            (mut next[0..n]).CopyFrom(out[0..n])
            out = next
        }
        (mut out[n..n + got]).CopyFrom(chunk[0..got])
        n += got
    }
}
`

const brOracleProg = `import std.compress
import std.hash
import std.mem

ReadExact(r: mut Reader, dst: mut []u8): ReadError!bool {
    var got := 0
    for got < dst.Len() {
        n := try r.Read(mut dst[got..dst.Len()])
        if n == 0 {
            return false
        }
        got += n
    }
    return true
}

GetI32(b: []u8, off: int): int {
    u := u32(b[off]) | (u32(b[off + 1]) << 8) | (u32(b[off + 2]) << 16) | (u32(b[off + 3]) << 24)
    return int(Trunc[i32](u))
}

PutU32(dst: mut []u8, off: int, v: u32) {
    dst[off] = Trunc[u8](v)
    dst[off + 1] = Trunc[u8](v >> 8)
    dst[off + 2] = Trunc[u8](v >> 16)
    dst[off + 3] = Trunc[u8](v >> 24)
}

WriteVerdict(w: mut Writer, v: u8, n: int, crc: u32, off: int): WriteError!void {
    var resp: [13]u8 = [0; 13]
    resp[0] = v
    PutU32(mut resp[..], 1, Trunc[u32](n))
    PutU32(mut resp[..], 5, crc)
    PutU32(mut resp[..], 9, Trunc[u32](off))
    try w.Bytes(resp[..])
    try w.Flush()
}

ErrCode(e: compress.Error|ReadError): u8 {
    match e {
        compress.Corrupt { return 67 }
        compress.Truncated { return 84 }
        compress.TooLarge { return 76 }
        OutOfMemory { return 77 }
        _ { return 82 }
    }
}

ErrOff(e: compress.Error|ReadError): int {
    match e {
        compress.Corrupt(offset) { return offset }
        _ { return 0 }
    }
}

ExecOOM(io: Io, parent: &Arena, outp: mut Writer, data: []u8, budget: int, limit: int, mode: int) {
    slab := parent.Slice[u8](budget).Must()
    var fx := mem.Fixed.New(mut slab[..])
    var ta := Arena.NewIn(fx.Alloc()) else {
        WriteVerdict(outp, 77, 0, 0, 0).Must()
        return
    }
    defer ta.Free()
    if mode == 0 {
        res := compress.Brotli(&ta, data, limit) else e {
            WriteVerdict(outp, ErrCode(e), 0, 0, ErrOff(e)).Must()
            return
        }
        WriteVerdict(outp, 79, res.Len(), hash.Crc32(res), 0).Must()
    } else if mode == 1 {
        res := compress.BrHarnessStream(&ta, io, data, 4, 1, 7, limit, 0, false) else e {
            WriteVerdict(outp, ErrCode(e), 0, 0, ErrOff(e)).Must()
            return
        }
        WriteVerdict(outp, 79, res.Len(), hash.Crc32(res), 0).Must()
    } else {
        res := compress.BrHarnessStream(&ta, io, data, 4, 1, 7, limit, 0, true) else e {
            WriteVerdict(outp, ErrCode(e), 0, 0, ErrOff(e)).Must()
            return
        }
        WriteVerdict(outp, 79, res.Len(), hash.Crc32(res), 0).Must()
    }
}

HandleOp(sys: &System, inp: mut Reader, outp: mut Writer, op: u8, arg1: int, arg2: int, arg3: int, dlen: int): bool {
    var scratch := Arena.New(sys.heap).Must()
    defer scratch.Free()
    data := scratch.Slice[u8](dlen).Must()
    if dlen > 0 {
        if !ReadExact(inp, mut data[..]).Must() {
            return false
        }
    }
    if op == 1 {
        res := compress.Brotli(&scratch, data[..], arg1) else e {
            WriteVerdict(outp, ErrCode(e), 0, 0, ErrOff(e)).Must()
            return true
        }
        WriteVerdict(outp, 79, res.Len(), hash.Crc32(res), 0).Must()
    } else if op == 2 {
        in_step := if (arg3 & 0xffff) > 0 { arg3 & 0xffff } else { 1 }
        out_step := if ((arg3 >> 16) & 0xffff) > 0 { (arg3 >> 16) & 0xffff } else { 1 }
        res := compress.BrHarnessStream(&scratch, sys.io, data[..], in_step, 1, out_step, arg1, arg2, false) else e {
            WriteVerdict(outp, ErrCode(e), 0, 0, ErrOff(e)).Must()
            return true
        }
        WriteVerdict(outp, 79, res.Len(), hash.Crc32(res), 0).Must()
    } else if op == 3 {
        in_step := if (arg3 & 0xffff) > 0 { arg3 & 0xffff } else { 1 }
        out_step := if ((arg3 >> 16) & 0xffff) > 0 { (arg3 >> 16) & 0xffff } else { 1 }
        res := compress.BrHarnessStream(&scratch, sys.io, data[..], in_step, 1, out_step, arg1, 0, true) else e {
            WriteVerdict(outp, ErrCode(e), 0, 0, ErrOff(e)).Must()
            return true
        }
        WriteVerdict(outp, 79, res.Len(), hash.Crc32(res), 0).Must()
    } else if op == 4 {
        ExecOOM(sys.io, &scratch, outp, data[..], arg1, arg2, arg3)
    } else {
        WriteVerdict(outp, 80, 0, 0, 0).Must()
    }
    return true
}

export Main(sys: &System) {
    var inp := sys.Stdin()
    var outp := sys.Stdout()
    var hdr: [17]u8 = [0; 17]
    for {
        ok := ReadExact(mut inp, mut hdr[0..1]).Must()
        if !ok || hdr[0] == 0 {
            break
        }
        op := hdr[0]
        if !ReadExact(mut inp, mut hdr[1..17]).Must() {
            break
        }
        arg1 := GetI32(hdr[..], 1)
        arg2 := GetI32(hdr[..], 5)
        arg3 := GetI32(hdr[..], 9)
        dlen := GetI32(hdr[..], 13)
        if !HandleOp(sys, mut inp, mut outp, op, arg1, arg2, arg3, dlen) {
            break
        }
    }
}
`

type brOracleClient struct {
	mu  sync.Mutex
	cmd *exec.Cmd
	in  io.WriteCloser
	out *bufio.Reader
	dir string
}

type brRes struct {
	verdict byte
	n       int
	crc     uint32
	off     int
}

func startBrOracle(t *testing.T, keepAlive bool) *brOracleClient {
	t.Helper()
	dir, err := os.MkdirTemp("", "broracle-*")
	if err != nil {
		t.Fatal(err)
	}
	stdDir := czStdCopy(t, dir)
	shimPath := filepath.Join(stdDir, "compress", "zz_br_piece_shim.mk")
	if err := os.WriteFile(shimPath, []byte(brPieceShim), 0o644); err != nil {
		t.Fatal(err)
	}
	exe := czBuildStd(t, dir, stdDir, brOracleProg)
	cmd := exec.Command(exe)
	stdin, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	c := &brOracleClient{
		cmd: cmd,
		in:  stdin,
		out: bufio.NewReader(stdout),
		dir: dir,
	}
	if !keepAlive {
		t.Cleanup(func() {
			c.close()
		})
	}
	return c
}

func (c *brOracleClient) close() {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.in != nil {
		_, _ = c.in.Write([]byte{0})
		_ = c.in.Close()
		c.in = nil
	}
	if c.cmd != nil {
		_ = c.cmd.Wait()
		c.cmd = nil
	}
	if c.dir != "" {
		_ = os.RemoveAll(c.dir)
		c.dir = ""
	}
}

func (c *brOracleClient) call(t testing.TB, op byte, arg1, arg2, arg3 int32, data []byte) brRes {
	t.Helper()
	c.mu.Lock()
	defer c.mu.Unlock()
	var hdr [17]byte
	hdr[0] = op
	binary.LittleEndian.PutUint32(hdr[1:5], uint32(arg1))
	binary.LittleEndian.PutUint32(hdr[5:9], uint32(arg2))
	binary.LittleEndian.PutUint32(hdr[9:13], uint32(arg3))
	binary.LittleEndian.PutUint32(hdr[13:17], uint32(len(data)))
	if _, err := c.in.Write(hdr[:]); err != nil {
		t.Fatalf("br oracle write hdr: %v", err)
	}
	if len(data) > 0 {
		if _, err := c.in.Write(data); err != nil {
			t.Fatalf("br oracle write data: %v", err)
		}
	}
	var resp [13]byte
	if _, err := io.ReadFull(c.out, resp[:]); err != nil {
		t.Fatalf("br oracle read resp: %v", err)
	}
	return brRes{
		verdict: resp[0],
		n:       int(int32(binary.LittleEndian.Uint32(resp[1:5]))),
		crc:     binary.LittleEndian.Uint32(resp[5:9]),
		off:     int(int32(binary.LittleEndian.Uint32(resp[9:13]))),
	}
}

type brVec struct {
	name string
	comp []byte
	len  int
	crc  uint32
}

var brGoogleVectors = []brVec{
	{"g/empty", []byte{0x06}, 0, 0x00000000},
	{"g/x", []byte{0x0b, 0x00, 0x80, 0x58, 0x03}, 1, 0xb7b2364b},
	{"g/64x", []byte{0x1b, 0x3f, 0x00, 0x00, 0x24, 0xb0, 0xe2, 0x99, 0x80, 0x12}, 64, 0xf22aab7b},
	{"g/10x10y", []byte{0x1b, 0x13, 0x00, 0x00, 0xa4, 0xb0, 0xb2, 0xea, 0x81, 0x47, 0x02, 0x8a}, 20, 0xafd8538b},
	{"g/xyzzy", []byte{0x0b, 0x02, 0x80, 0x58, 0x79, 0x7a, 0x7a, 0x79, 0x03}, 5, 0x7d192963},
	{"g/quickfox", []byte{0x0b, 0x15, 0x80, 0x54, 0x68, 0x65, 0x20, 0x71, 0x75, 0x69, 0x63, 0x6b, 0x20, 0x62, 0x72, 0x6f, 0x77, 0x6e, 0x20, 0x66, 0x6f, 0x78, 0x20, 0x6a, 0x75, 0x6d, 0x70, 0x73, 0x20, 0x6f, 0x76, 0x65, 0x72, 0x20, 0x74, 0x68, 0x65, 0x20, 0x6c, 0x61, 0x7a, 0x79, 0x20, 0x64, 0x6f, 0x67, 0x03}, 43, 0x414fa339},
	{"g/ukkonooa", []byte{0x1b, 0x76, 0x00, 0x00, 0x14, 0x4a, 0xac, 0x9b, 0x7a, 0xbd, 0xe1, 0x97, 0x9d, 0x7f, 0x8e, 0xc2, 0x82, 0x36, 0x0e, 0x9c, 0xe0, 0x90, 0x03, 0xf7, 0x8b, 0x9e, 0x38, 0xe6, 0xb6, 0x00, 0xab, 0xc3, 0xca, 0xa0, 0xc2, 0xda, 0x66, 0x36, 0xdc, 0xcd, 0x80, 0x8d, 0x2e, 0x21, 0xd7, 0x6e, 0xe3, 0xea, 0x4c, 0xb8, 0xf0, 0xd2, 0xb8, 0xc7, 0xc2, 0x70, 0x4d, 0x3a, 0xf0, 0x69, 0x7e, 0xa1, 0xb8, 0x45, 0x73, 0xab, 0xc4, 0x57, 0x1e}, 119, 0x4447121f},
	{"g/monkey", []byte{0x1b, 0x4a, 0x03, 0x00, 0x8c, 0x94, 0x6e, 0xde, 0xb4, 0xd7, 0x96, 0xb1, 0x78, 0x86, 0xf2, 0x2d, 0xe1, 0x1a, 0xbc, 0x0b, 0x1c, 0xba, 0xa9, 0xc7, 0xf7, 0xcc, 0x6e, 0xb2, 0x42, 0x34, 0x51, 0x44, 0x8b, 0x4e, 0x13, 0x08, 0xa0, 0xcd, 0x6e, 0xe8, 0x2c, 0xa5, 0x53, 0xa1, 0x9c, 0x5d, 0x2c, 0x1d, 0x23, 0x1a, 0xd2, 0x56, 0xbe, 0xdb, 0xeb, 0x26, 0xba, 0x03, 0x65, 0x7c, 0x96, 0x6a, 0xa2, 0x76, 0xec, 0xef, 0x87, 0x47, 0x33, 0xd6, 0x27, 0x0e, 0x63, 0x95, 0xe2, 0x1d, 0x8d, 0x2c, 0xc5, 0xd1, 0x28, 0x9f, 0x60, 0x94, 0x6f, 0x02, 0x8b, 0xdd, 0xaa, 0x64, 0x94, 0x2c, 0x1e, 0x3b, 0x65, 0x7c, 0x07, 0x45, 0x5a, 0xb2, 0xe2, 0xfc, 0x49, 0x81, 0x2c, 0x9f, 0x40, 0xae, 0xef, 0x68, 0x81, 0xac, 0x16, 0x7a, 0x0f, 0xf5, 0x3b, 0x6d, 0x1c, 0xb9, 0x1e, 0x2d, 0x5f, 0xd5, 0xc8, 0xaf, 0x5e, 0x85, 0xaa, 0x05, 0xbe, 0x53, 0x75, 0xc2, 0xb0, 0x22, 0x8a, 0x15, 0xc6, 0xa3, 0xb1, 0xe6, 0x42, 0x14, 0xf4, 0x84, 0x54, 0x53, 0x19, 0x5f, 0xbe, 0xc3, 0xf2, 0x1d, 0xd1, 0xb7, 0xe5, 0xdd, 0xb6, 0xd9, 0x23, 0xc6, 0xf6, 0x9f, 0x9e, 0xf6, 0x4d, 0x65, 0x30, 0xfb, 0xc0, 0x71, 0x45, 0x04, 0xad, 0x03, 0xb5, 0xbe, 0xc9, 0xcb, 0xfd, 0xe2, 0x50, 0x5a, 0x46, 0x74, 0x04, 0x0d, 0xff, 0x20, 0x04, 0x77, 0xb2, 0x6d, 0x27, 0xbf, 0x47, 0xa9, 0x9d, 0x1b, 0x96, 0x2c, 0x62, 0x90, 0x23, 0x8b, 0xe0, 0xf8, 0x1d, 0xcf, 0xaf, 0x1d, 0x3d, 0xee, 0x8a, 0xc8, 0x75, 0x23, 0x66, 0xdd, 0xde, 0xd6, 0x6d, 0xe3, 0x2a, 0x82, 0x8a, 0x78, 0x8a, 0xdb, 0xe6, 0x20, 0x4c, 0xb7, 0x5c, 0x63, 0xba, 0x30, 0xe3, 0x3f, 0xb6, 0xee, 0x8c, 0x22, 0xa2, 0x2a, 0xb0, 0x22, 0x0a, 0x99, 0xff, 0x3d, 0x62, 0x51, 0xee, 0x08, 0xf6, 0x3d, 0x4a, 0xe4, 0xcc, 0xef, 0x22, 0x87, 0x11, 0xe2, 0x83, 0x28, 0xe4, 0xf5, 0x8f, 0x35, 0x19, 0x63, 0x5b, 0xe1, 0x5a, 0x92, 0x73, 0xdd, 0xa1, 0x50, 0x9d, 0x38, 0x5c, 0xeb, 0xb5, 0x03, 0x6a, 0x64, 0x90, 0x94, 0xc8, 0x8d, 0xfb, 0x2f, 0x8a, 0x86, 0x22, 0xcc, 0x1d, 0x87, 0xe0, 0x48, 0x0a, 0x96, 0x77, 0x90, 0x39, 0xc6, 0x23, 0x23, 0x48, 0xfb, 0x11, 0x47, 0x56, 0xca, 0x20, 0xe3, 0x42, 0x81, 0xf7, 0x77, 0x32, 0xc1, 0xa5, 0x5c, 0x40, 0x21, 0x65, 0x17, 0x40, 0x29, 0x17, 0x17, 0x6c, 0x56, 0x32, 0x98, 0x38, 0x06, 0xdc, 0x99, 0x4d, 0x33, 0x29, 0xbb, 0x02, 0xdf, 0x4c, 0x26, 0x93, 0x6c, 0x17, 0x82, 0x86, 0x20, 0xd7, 0x03, 0x79, 0x7d, 0x9a, 0x00, 0xd7, 0x87, 0x00, 0xe7, 0x0b, 0x66, 0xe3, 0x4c, 0x66, 0x71, 0x67, 0x08, 0x32, 0xf9, 0x08, 0x3e, 0x81, 0x33, 0xcd, 0x17, 0x72, 0x31, 0xf0, 0xb8, 0x94, 0x52, 0x4b, 0x90, 0x31, 0x8e, 0x68, 0xc1, 0xef, 0x90, 0xc9, 0xe5, 0xf2, 0x61, 0x09, 0x72, 0x25, 0xad, 0xec, 0xc5, 0x62, 0xc0, 0x0b, 0x12, 0x05, 0xf7, 0x91, 0x75, 0x0d, 0xee, 0x61, 0x2e, 0x2e, 0x19, 0x09, 0xc2, 0x03}, 843, 0x299d10ec},
	{"g/zeros", []byte{0x5b, 0xff, 0xff, 0x03, 0x60, 0x02, 0x20, 0x1e, 0x0b, 0x28, 0xf7, 0x7e, 0x00}, 262144, 0xe20eea22},
	{"g/backward65536", []byte{0x5b, 0xff, 0x00, 0x01, 0x40, 0x0a, 0x00, 0xab, 0x16, 0x7b, 0xac, 0x00, 0x48, 0x4e, 0x73, 0xed, 0x01, 0x92, 0x03}, 65792, 0xdc79acdc},
	{"g/quickfox_repeated", []byte{0x5b, 0xff, 0xaf, 0x02, 0xc0, 0x22, 0x79, 0x5c, 0xfb, 0x5a, 0x8c, 0x42, 0x3b, 0xf4, 0x25, 0x55, 0x19, 0x5a, 0x92, 0x99, 0xb1, 0x35, 0xc8, 0x19, 0x9e, 0x9e, 0x0a, 0x7b, 0x4b, 0x90, 0xb9, 0x3c, 0x98, 0xc8, 0x09, 0x40, 0xf3, 0xe6, 0xd9, 0x4d, 0xe4, 0x6d, 0x65, 0x1b, 0x27, 0x87, 0x13, 0x5f, 0xa6, 0xe9, 0x30, 0x96, 0x7b, 0x3c, 0x15, 0xd8, 0x53, 0x1c}, 176128, 0x9ab18ce5},
}

func brEdgeVectors() []brVec {
	dictXformsExp := []byte("\x74\x69\x6d\x65\x44\x6f\x77\x6e\x20\xc2\xa0\x6c\x69\x66\x65\x57\x4f\x52\x4c\x44\x22\x69\x6e\x70\x75\x74\x20\x74\x79\x70\x65\x3d\x22\x74\x65\x78\x22\x69\x6e\x70\x75\x74\x20\x74\x79\x70\x65\x3d\x79\x70\x65\x3d\x79\x65\x3d\x79\x70\x65\x3d\x79\x65\x3d\x79\x70\x65\x3d\x79\x65\x3d\x79\x70\x65\x3d\x79\x65\x3d\x79\x70")
	deep15Exp := []byte("\x0a\x0b\x0c\x0d\x0e\x0f\x10\x11\x12\x13\x14\x15\x16\x17\x18\x19\x19\x18\x0a")

	metaUncomp := make([]byte, 285)
	copy(metaUncomp[0:], []byte("\x21\x8b\x00META!&\x40\x00"))
	for i := 11; i < 268; i++ {
		metaUncomp[i] = 0xaa
	}
	copy(metaUncomp[268:], []byte("\x60\x00\x08hello brotli!\x03"))
	metaExp := []byte("hello brotli!")

	blocksTail := []byte("\xe1\x00\x30\x1a\xd1\x04\x20\x2a\x03\x10\x51\x00\x00\x3c\x56\xd6\x0f\xd8\xdf\x1f\x4a\x78\x85\xa5\x15\x59\x41\x48\x8c\x12\x5f\x7c\xf3\x20\xd2\x30\x0f")
	blocksWrap := make([]byte, 4+1020+len(blocksTail))
	copy(blocksWrap[0:4], []byte("\x21\xec\x0f\x04"))
	for k := 0; k < 1020; k++ {
		blocksWrap[4+k] = byte(k*37 + 13)
	}
	copy(blocksWrap[1024:], blocksTail)

	return []brVec{
		{"e/w10", []byte{0xa1, 0x01}, 0, 0},
		{"e/w16", []byte{0x06}, 0, 0},
		{"e/w17", []byte{0x81, 0x01}, 0, 0},
		{"e/w22", []byte{0x3b}, 0, 0},
		{"e/w24", []byte{0x3f}, 0, 0},
		{"e/simple_unsorted3", []byte{0xa2, 0x00, 0x00, 0x00, 0xe4, 0x98, 0x58, 0x58, 0xc0, 0x10, 0x00, 0x3a}, 6, crc32.ChecksumIEEE([]byte("ccabac"))},
		{"e/dict_xforms", []byte{0xa2, 0x09, 0x00, 0x86, 0x00, 0x00, 0x70, 0x00, 0x00, 0xa8, 0x81, 0x53, 0x86, 0xa6, 0x42, 0xab, 0x82, 0x16, 0x08, 0xdc, 0xc6, 0x10, 0x97, 0xcf, 0xbd, 0x7c, 0x9e, 0xeb, 0x69, 0xa6, 0x2d, 0x01, 0xbf, 0xc0, 0x64, 0x07, 0x3c, 0x97, 0x60, 0x57, 0x12, 0x4a, 0x82, 0x4f}, len(dictXformsExp), crc32.ChecksumIEEE(dictXformsExp)},
		{"e/deep15", []byte{0x42, 0x02, 0x00, 0x00, 0x50, 0x55, 0x44, 0x55, 0x55, 0x00, 0x00, 0x00, 0x00, 0x00, 0x48, 0x2c, 0x6a, 0x1e, 0x59, 0x3d, 0x7b, 0xff, 0x01, 0x51, 0x00, 0xd1, 0xee, 0x7d, 0xbf, 0xbf, 0x7f, 0xff, 0xfd, 0xef, 0xff, 0xfe, 0xdf, 0xff, 0xf7, 0xff, 0xfb, 0xff, 0xff, 0xff, 0xff, 0x7f, 0x00}, len(deep15Exp), crc32.ChecksumIEEE(deep15Exp)},
		{"e/meta_and_uncomp", metaUncomp, len(metaExp), crc32.ChecksumIEEE(metaExp)},
		{"e/blocks_cmap_imtf_wrap", blocksWrap, 1035, 0x690e9827},
	}
}

func TestCompress_Brotli(t *testing.T) {
	c := startBrOracle(t, false)
	all := append(append([]brVec(nil), brGoogleVectors...), brEdgeVectors()...)

	t.Run("ReferenceAndEdges", func(t *testing.T) {
		for _, v := range all {
			limit := int32(v.len + 64)
			r1 := c.call(t, 1, limit, 0, 0, v.comp)
			if r1.verdict != 'O' || r1.n != v.len || r1.crc != v.crc {
				t.Fatalf("%s one-shot got (%c, n=%d, crc=%#x), want (O, n=%d, crc=%#x)", v.name, r1.verdict, r1.n, r1.crc, v.len, v.crc)
			}
			// 1-byte input and 1-byte output streaming via BrotliDecoder.
			step := int32(1 | (1 << 16))
			if v.len > 4096 {
				step = int32(7 | (64 << 16))
			}
			r2 := c.call(t, 2, -1, 0, step, v.comp)
			if r2.verdict != 'O' || r2.n != v.len || r2.crc != v.crc {
				t.Fatalf("%s stream got (%c, n=%d, crc=%#x), want (O, n=%d, crc=%#x)", v.name, r2.verdict, r2.n, r2.crc, v.len, v.crc)
			}
			// BrotliContent.wrap
			r3 := c.call(t, 3, -1, 0, step, v.comp)
			if r3.verdict != 'O' || r3.n != v.len || r3.crc != v.crc {
				t.Fatalf("%s wrap got (%c, n=%d, crc=%#x), want (O, n=%d, crc=%#x)", v.name, r3.verdict, r3.n, r3.crc, v.len, v.crc)
			}
		}
	})

	t.Run("LimitsAndWindowBounds", func(t *testing.T) {
		// e/w16 has WBITS=16 -> (1<<16)-16 = 65520 window
		if r := c.call(t, 2, -1, 65520, int32(1|(1<<16)), []byte{0x06}); r.verdict != 'O' || r.n != 0 {
			t.Fatalf("w16 at exact limit: got %+v", r)
		}
		if r := c.call(t, 2, -1, 65519, int32(1|(1<<16)), []byte{0x06}); r.verdict != 'L' {
			t.Fatalf("w16 below limit: got %c, want L", r.verdict)
		}
		// Limit below decoded length fails TooLarge on non-empty vectors.
		for _, v := range all {
			if v.len == 0 {
				continue
			}
			r := c.call(t, 1, int32(v.len-1), 0, 0, v.comp)
			if r.verdict != 'L' {
				t.Fatalf("%s limit=%d got %c, want L", v.name, v.len-1, r.verdict)
			}
		}
	})

	t.Run("CorruptAndTruncations", func(t *testing.T) {
		badCases := []struct {
			name string
			data []byte
			want byte
		}{
			{"empty_eof", nil, 'T'},
			{"bad_wbits_0010001", []byte{0x91, 0x01}, 'C'},
			{"bad_empty_fillbit", []byte{0x0e}, 'C'},
			{"bad_meta_resv", []byte{0x1c}, 'C'},
			{"bad_mskip_top", []byte{0x5c, 0x05, 0x00, 0x00}, 'C'},
			{"bad_mnib_top", []byte{0x14, 0x00, 0x00, 0x01}, 'C'},
			{"bad_dist_nonpos", []byte{0x42, 0x01, 0x00, 0x04, 0x44, 0x50, 0x01, 0x02, 0x49, 0x19, 0x20, 0x03}, 'C'},
		}
		for _, bc := range badCases {
			r1 := c.call(t, 1, 65536, 0, 0, bc.data)
			r2 := c.call(t, 2, 65536, 0, int32(1|(1<<16)), bc.data)
			if r1.verdict != bc.want || r2.verdict != bc.want {
				t.Fatalf("%s got (one=%c, stream=%c), want %c", bc.name, r1.verdict, r2.verdict, bc.want)
			}
		}
		// Every proper prefix of dict_xforms and ukkonooa must report Truncated.
		for _, sample := range [][]byte{all[6].comp, all[len(all)-4].comp} {
			for k := 0; k < len(sample); k++ {
				r1 := c.call(t, 1, 65536, 0, 0, sample[:k])
				r2 := c.call(t, 2, 65536, 0, int32(1|(1<<16)), sample[:k])
				if r1.verdict != 'T' || r2.verdict != 'T' {
					t.Fatalf("prefix len=%d got (one=%c, stream=%c), want T", k, r1.verdict, r2.verdict)
				}
			}
		}
	})

	t.Run("ContentAndDecoderOOM", func(t *testing.T) {
		// Small Fixed arena capacities force OOM during initialization, Huffman tables, window alloc, and output growth; none may panic.
		sample := all[7].comp // monkey
		for _, mode := range []int32{0, 1, 2} {
			sawOOM := false
			sawOK := false
			for _, budget := range []int32{256, 1024, 4096, 8192, 16384, 32768, 65536} {
				r := c.call(t, 4, budget, 4096, mode, sample)
				switch r.verdict {
				case 'M':
					sawOOM = true
				case 'R':
					if mode != 2 {
						t.Fatalf("mode=%d budget=%d unexpected ReadError verdict %c", mode, budget, r.verdict)
					}
					sawOOM = true
				case 'O':
					sawOK = true
					if r.n != all[7].len || r.crc != all[7].crc {
						t.Fatalf("mode=%d budget=%d bad output n=%d crc=%#x", mode, budget, r.n, r.crc)
					}
				default:
					t.Fatalf("mode=%d budget=%d unexpected verdict %c", mode, budget, r.verdict)
				}
			}
			if !sawOOM || !sawOK {
				t.Fatalf("mode=%d expected both OOM and OK across budget ramp (oom=%v ok=%v)", mode, sawOOM, sawOK)
			}
		}
	})
}

var brFuzzSrv struct {
	mu     sync.Mutex
	failed bool
	client *brOracleClient
}

func getBrFuzzClient(t *testing.T) *brOracleClient {
	brFuzzSrv.mu.Lock()
	defer brFuzzSrv.mu.Unlock()
	if brFuzzSrv.failed {
		t.Fatal("br fuzz oracle initialization previously failed")
	}
	if brFuzzSrv.client == nil {
		brFuzzSrv.failed = true
		c := startBrOracle(t, true)
		brFuzzSrv.client = c
		brFuzzSrv.failed = false
	}
	return brFuzzSrv.client
}

func FuzzCompress_Brotli(f *testing.F) {
	for _, v := range brGoogleVectors {
		if len(v.comp) <= 1024 {
			f.Add(v.comp)
		}
	}
	for _, v := range brEdgeVectors() {
		f.Add(v.comp)
	}
	f.Add([]byte{0x5b, 0xff, 0x00, 0x01, 0x40, 0x0a, 0x00, 0xab, 0x16, 0x7b, 0xac, 0x00, 0x48, 0x4e, 0xdf, 0xed, 0x01, 0x92, 0x03})

	f.Fuzz(func(t *testing.T, data []byte) {
		c := getBrFuzzClient(t)

		const lim = 8192
		r1 := c.call(t, 1, lim, 0, 0, data)
		r2 := c.call(t, 2, lim, 0, int32(1|(1<<16)), data)
		if r1.verdict != r2.verdict {
			t.Fatalf("one-shot verdict %c != stream %c (n1=%d n2=%d)", r1.verdict, r2.verdict, r1.n, r2.n)
		}
		if r1.verdict == 'O' && (r1.n != r2.n || r1.crc != r2.crc) {
			t.Fatalf("output mismatch: one-shot (%d,%#x) vs stream (%d,%#x)", r1.n, r1.crc, r2.n, r2.crc)
		}
	})
}
