// Why: pure-Mk RFC 7932 Brotli decompression gives std.compress and std.http
// full support for brotli-compressed streams and Content-Encoding: br without
// C dependencies or unsafe blocks.
//
// What: Brotli (one-shot), BrotliDecoder (streaming Decoder with lazy sliding
// window and Reader integration), and BrotliContent (Content coding "br").
//
// How: a resumable state machine decodes RFC 7932 stream headers (WBITS 10..24),
// empty/uncompressed/compressed meta-blocks, simple and complex canonical
// prefix codes (2-level root+subtable), block switching, context modeling
// (LSB6/MSB6/UTF8/Signed + IMTF), distance cache, and the static dictionary
// with all 121 transforms into a power-of-two ring buffer backed by an Arena.

import std.core

// Error codes held inside BState.bad.
const BBOk = 0
const BBCorrupt = 1
const BBTruncated = 2
const BBTooLarge = 3
const BBOom = 4

// Decoder phases for resumable meta-block and command decoding.
const BPWbits0 = 0
const BPWbits1 = 1
const BPWbits2 = 2
const BPMbStart = 3
const BPMbEmptyFlag = 4
const BPMbMnibbles = 5
const BPMbMetaFlags = 6
const BPMbMetaLen = 7
const BPMbMetaAlign = 8
const BPMbMetaSkip = 9
const BPMbMlen = 10
const BPMbUncompFlag = 11
const BPMbUncompAlign = 12
const BPMbUncompCopy = 13
const BPHdrCat = 14
const BPHdrDistParams = 15
const BPHdrCmodes = 16
const BPHdrNTreesL = 17
const BPHdrCmapL = 18
const BPHdrNTreesD = 19
const BPHdrCmapD = 20
const BPHdrTrees = 21
const BPDataIaC = 22
const BPDataInsExtra = 23
const BPDataCopyExtra = 24
const BPDataLitLoop = 25
const BPDataDistSym = 26
const BPDataDistExtra = 27
const BPDataBackCopy = 28
const BPDataDictCopy = 29
const BPTailAlign = 30
const BPDone = 31

// Prefix tree reader sub-states.
const BTsIdle = 0
const BTsInit = 1
const BTsSimpleCount = 2
const BTsSimpleSyms = 3
const BTsSimpleSelect = 4
const BTsClLens = 5
const BTsSymLens = 6
const BTsSymRepExtra = 7

// Context map reader sub-states.
const BCmIdle = 0
const BCmRleFlag = 1
const BCmRleVal = 2
const BCmTree = 3
const BCmSyms = 4
const BCmRleExtra = 5
const BCmImtf = 6

const BInBufCap = 4096
const BInitialPoolCap = 4096
const BInitialWinCap = 1024

// The most prefix trees a meta-block declares: 256 literal trees, 256
// insert-and-copy block types and 256 distance trees.
const BMaxTrees = 768

// Order in which complex prefix code-length code lengths are stored (RFC 3.5).
const BrClOrder: [18]int = [1, 2, 3, 4, 0, 5, 17, 6, 16, 7, 8, 9, 10, 11, 12, 13, 14, 15]

// Distance short-code offsets relative to last (4..9) and second-last (10..15).
const BrShortDelta: [12]int = [-1, 1, -2, 2, -3, 3, -1, 1, -2, 2, -3, 3]

// Two-level canonical Huffman table handle stored in BState.pool.
// When root_bits == 0, decoding consumes 0 bits and yields single.
struct BTree {
    off: int
    root_bits: int
    single: int
}

BEmptyTree(): BTree {
    return BTree(off: 0, root_bits: 0, single: 0)
}

// BState holds all mutable streaming state for Brotli decompression.
struct BState {
    arena: &Arena
    win_limit: int
    phase: int
    bad: int
    eoff: int

    // Input bytes and LSB-first 64-bit accumulator (unused top bits always 0).
    in_buf: ?mut []u8
    ip: int
    ilen: int
    in_total: int
    in_eof: bool
    bb: u64
    nb: int

    // Sliding window ring buffer and last-two literal bytes (p1 is most recent).
    win: ?mut []u8
    win_cap: int
    win_max: int
    wsize: int
    total_written: int
    p1: u8
    p2: u8

    // Distance ring buffer [4th, 3rd, 2nd, last] initialized to [16, 15, 11, 4].
    dist_rb: [4]int
    rb_idx: int

    // Current meta-block header state.
    is_last: bool
    mnibbles: int
    mskip_bytes: int
    mskip_len: int
    mlen: int
    mb_written: int
    hdr_cat: int
    hdr_sub: int
    nbltypes: [3]int
    btype: [3]int
    bprev: [3]int
    blen: [3]int
    btype_trees: [3]BTree
    blen_trees: [3]BTree
    npostfix: int
    ndirect: int
    dist_alpha: int
    cmode: [256]u8
    cmode_i: int
    ntrees_l: int
    ntrees_d: int
    cmap_l: ?mut []u8
    cmap_l_cap: int
    cmap_d: ?mut []u8
    cmap_d_cap: int
    trees: ?mut []BTree
    trees_cap: int
    tree_idx: int
    tree_total: int

    // Huffman table entry pool shared within a meta-block.
    pool: ?mut []u32
    pool_cap: int
    pool_used: int

    // Active command state.
    ins_code: int
    copy_code: int
    zero_dist: bool
    rem_lit: int
    clen: int
    dist: int
    dist_hcode: int
    dist_lcode: int
    ndistbits: int
    rem_copy: int
    copy_dist: int
    xform_buf: [40]u8
    xform_len: int
    xform_off: int

    // Shared sub-state for block switches, VLC integers, prefix trees and cmaps.
    sw_active: bool
    sw_step: int
    sw_cat: int
    sw_sym: int
    vlc_step: int
    vlc_k: int
    ts_state: int
    ts_alpha: int
    ts_nsym: int
    ts_sym_i: int
    ts_alpha_bits: int
    ts_syms: [4]int
    ts_cl_lens: [18]u8
    ts_cl_idx: int
    ts_cl_space: int
    ts_cl_nz: int
    ts_cl_last: int
    ts_cl_table: [32]u32
    ts_cl_root_bits: int
    ts_cl_single: int
    ts_lens: [704]u8
    ts_codes: [704]u16
    ts_sym: int
    ts_prev_len: int
    ts_rep: int
    ts_rep_code: int
    ts_space: int
    ts_nz: int
    ts_pending: int
    cm_state: int
    cm_size: int
    cm_ntrees: int
    cm_rle_max: int
    cm_idx: int
    cm_sym: int
    cm_tree: BTree
}

BAllocIn(a: &Arena): ?mut []u8 {
    s := a.Slice[u8](BInBufCap) else {
        return none
    }
    return some(s)
}

// BTakeIn asks the arena again for the input buffer NewBState could not
// take. Nothing has been decoded while it is missing, so OutOfMemory is
// the only error the state can hold then, and taking the buffer clears it.
BTakeIn(s: mut BState) {
    if s.in_buf.IsSome() {
        return
    }
    if b := BAllocIn(s.arena) {
        s.in_buf = some(b)
        s.bad = BBOk
    }
}

// NewBState initializes a fresh Brotli decoder state bounded by window_limit.
NewBState(a: &Arena, window_limit: int): BState {
    var bad := BBOk
    var in_buf: ?mut []u8 = none
    if s := BAllocIn(a) {
        in_buf = some(s)
    } else {
        bad = BBOom
    }
    return BState(
        arena: a,
        win_limit: Lim(window_limit),
        phase: BPWbits0,
        bad: bad,
        eoff: 0,
        in_buf: in_buf,
        ip: 0,
        ilen: 0,
        in_total: 0,
        in_eof: false,
        bb: 0,
        nb: 0,
        win: none,
        win_cap: 0,
        win_max: 0,
        wsize: 0,
        total_written: 0,
        p1: 0,
        p2: 0,
        dist_rb: [16, 15, 11, 4],
        rb_idx: 0,
        is_last: false,
        mnibbles: 0,
        mskip_bytes: 0,
        mskip_len: 0,
        mlen: 0,
        mb_written: 0,
        hdr_cat: 0,
        hdr_sub: 0,
        nbltypes: [1, 1, 1],
        btype: [0, 0, 0],
        bprev: [1, 1, 1],
        blen: [0, 0, 0],
        btype_trees: [BEmptyTree(), BEmptyTree(), BEmptyTree()],
        blen_trees: [BEmptyTree(), BEmptyTree(), BEmptyTree()],
        npostfix: 0,
        ndirect: 0,
        dist_alpha: 0,
        cmode: [0; 256],
        cmode_i: 0,
        ntrees_l: 1,
        ntrees_d: 1,
        cmap_l: none,
        cmap_l_cap: 0,
        cmap_d: none,
        cmap_d_cap: 0,
        trees: none,
        trees_cap: 0,
        tree_idx: 0,
        tree_total: 0,
        pool: none,
        pool_cap: 0,
        pool_used: 0,
        ins_code: 0,
        copy_code: 0,
        zero_dist: false,
        rem_lit: 0,
        clen: 0,
        dist: 0,
        dist_hcode: 0,
        dist_lcode: 0,
        ndistbits: 0,
        rem_copy: 0,
        copy_dist: 0,
        xform_buf: [0; 40],
        xform_len: 0,
        xform_off: 0,
        sw_active: false,
        sw_step: 0,
        sw_cat: 0,
        sw_sym: 0,
        vlc_step: 0,
        vlc_k: 0,
        ts_state: BTsIdle,
        ts_alpha: 0,
        ts_nsym: 0,
        ts_sym_i: 0,
        ts_alpha_bits: 0,
        ts_syms: [0; 4],
        ts_cl_lens: [0; 18],
        ts_cl_idx: 0,
        ts_cl_space: 0,
        ts_cl_nz: 0,
        ts_cl_last: 0,
        ts_cl_table: [0; 32],
        ts_cl_root_bits: 0,
        ts_cl_single: 0,
        ts_lens: [0; 704],
        ts_codes: [0; 704],
        ts_sym: 0,
        ts_prev_len: 8,
        ts_rep: 0,
        ts_rep_code: 0,
        ts_space: 0,
        ts_nz: 0,
        ts_pending: 0,
        cm_state: BCmIdle,
        cm_size: 0,
        cm_ntrees: 0,
        cm_rle_max: 0,
        cm_idx: 0,
        cm_sym: 0,
        cm_tree: BEmptyTree(),
    )
}

BReadSlice(dec: mut BrotliDecoder, r: mut Reader, dst: mut []u8): Error!int {
    return dec.Read(r, dst) else {
        if err := dec.Cause() {
            fail err
        }
        fail Truncated
    }
}

/// Decompresses a complete RFC 7932 brotli stream from data, failing with
/// TooLarge when the output exceeds limit, Corrupt on invalid compressed data,
/// Truncated if data ends prematurely, or OutOfMemory if a cannot grow.
export Brotli(a: &Arena, data: []u8, limit: int): Error![]u8 from a {
    lim := Lim(limit)
    var dec := BrotliDecoder.New(a)
    if err := dec.Cause() {
        fail err
    }
    var r := Reader.Of(data)
    cap := FirstCap(data.Len(), lim)
    var out := try a.Slice[u8](cap)
    var n := 0
    for {
        if n == out.Len() {
            if n == lim {
                var probe: [1]u8 = [0]
                got := try BReadSlice(mut dec, mut r, mut probe[..])
                if got > 0 {
                    fail TooLarge
                }
                return out[0..n]
            }
            next_cap := if out.Len() <= lim / 2 { out.Len() * 2 } else { lim }
            next := try a.Slice[u8](next_cap)
            (mut next[0..n]).CopyFrom(out[0..n])
            out = next
        }
        got := try BReadSlice(mut dec, mut r, mut out[n..out.Len()])
        if got == 0 {
            return out[0..n]
        }
        n += got
    }
}

/// Streaming RFC 7932 brotli decompressor backed by an Arena.
///
/// The sliding window starts small and grows lazily up to the stream's WBITS
/// bound (at most 16 MiB - 16 B, or window_limit when created with
/// NewWithLimit).
export view struct BrotliDecoder {
    f: core.Filtered[BState]
}

/// Returns a BrotliDecoder using a, permitting any RFC 7932 window size
/// (WBITS 10..24, up to 16 MiB - 16 B). It cannot fail: when a cannot give
/// the input buffer, Cause is OutOfMemory and each Read asks a again.
export BrotliDecoder.New(a: &Arena): BrotliDecoder {
    return BrotliDecoder(f: core.Filtered[BState].New(NewBState(a, BrMaxWindow)))
}

/// Returns a BrotliDecoder whose sliding window is bounded by window_limit
/// bytes. Streams declaring a larger window fail with TooLarge. It cannot
/// fail, as New.
export BrotliDecoder.NewWithLimit(a: &Arena, window_limit: int): BrotliDecoder {
    return BrotliDecoder(f: core.Filtered[BState].New(NewBState(a, window_limit)))
}

/// Reads up to buf.Len() uncompressed bytes from r, returning 0 at the end of
/// the brotli stream. Fails with Error on malformed, truncated, or oversized
/// streams, or ReadError when reading from r fails. While the arena has not
/// given the input buffer it asks again, and fails with OutOfMemory when the
/// arena still cannot; an allocation that fails later ends the stream with
/// OutOfMemory.
export BrotliDecoder.Read(mut self, r: mut Reader, buf: mut []u8): Error|ReadError!int {
    s := self.f.Mut()
    if buf.Len() > 0 {
        BTakeIn(s)
    }
    if err := BCause(&*s) {
        fail err
    }
    if buf.Len() == 0 {
        return 0
    }
    n := BrotliFill(s, r, buf) else e {
        if err := BCause(&*s) {
            fail err
        }
        fail e
    }
    return n
}

/// Wraps r as a Reader yielding uncompressed bytes using buf as its inline
/// buffer. Any compress.Error is surfaced as ReadError and retained in Cause.
/// While the arena has not given the input buffer, each read asks it again,
/// as Read does.
export BrotliDecoder.Reader(mut self, r: mut Reader, buf: mut []u8): Reader from self, r, buf {
    return (&BrotliPort).Reader(mut self.f, r, buf)
}

/// Returns the compress.Error that ended decoding, or none while valid.
export BrotliDecoder.Cause(&self): ?Error {
    return BCause(self.f.Ref())
}

/// The RFC 7932 brotli HTTP content coding ("br").
export const BrotliContent = Content(name: "br", wrap: BrotliReader)

// BrotliReader wraps src with a lazy BrotliDecoder allocated in a.
BrotliReader(a: &Arena, src: mut Reader, buf: mut []u8): OutOfMemory!Reader from a, src, buf {
    dec := BrotliDecoder.New(a)
    if dec.Cause().IsSome() {
        fail OutOfMemory
    }
    d := try a.Put(dec)
    return d.Reader(src, buf)
}

BCause(s: &BState): ?Error {
    if s.bad == BBCorrupt {
        e: Error = Corrupt(offset: s.eoff)
        return some(e)
    }
    if s.bad == BBTruncated {
        e: Error = Truncated
        return some(e)
    }
    if s.bad == BBTooLarge {
        e: Error = TooLarge
        return some(e)
    }
    if s.bad == BBOom {
        e: Error = OutOfMemory
        return some(e)
    }
    return none
}

const BrotliPort = core.FilterPort[BState].New(BrotliFill)

BSetErr(s: mut BState, kind: int): ReadError {
    if s.bad == BBOk {
        s.bad = kind
        consumed := s.in_total - (s.ilen - s.ip) - ((s.nb + 7) >> 3)
        s.eoff = if consumed < 0 { 0 } else { consumed }
    }
    return ReadError
}

// BEnsureIn pulls one non-empty chunk into s.in_buf unless r hits EOF.
BEnsureIn(s: mut BState, r: mut Reader): ReadError!bool {
    if s.ip < s.ilen {
        return true
    }
    if s.in_eof {
        return false
    }
    var got := 0
    if ib := mut s.in_buf {
        got = try r.Read(mut ib[..])
    } else {
        fail BSetErr(s, BBOom)
    }
    if got == 0 {
        s.in_eof = true
        return false
    }
    s.ip = 0
    s.ilen = got
    s.in_total += got
    return true
}

// BFillMin pulls bytes into s.bb until s.nb >= want or EOF is reached.
BFillMin(s: mut BState, r: mut Reader, want: int): ReadError!void {
    for s.nb < want && s.nb <= 56 {
        if !try BEnsureIn(s, r) {
            return
        }
        var byte_val: u8 = 0
        if ib := &s.in_buf {
            byte_val = ib[s.ip]
        }
        s.bb = s.bb | (u64(byte_val) << s.nb)
        s.ip += 1
        s.nb += 8
    }
}

// BReadBits reads exactly n (0..24) bits into an int, failing Truncated at EOF.
BReadBits(s: mut BState, r: mut Reader, n: int): ReadError!int {
    if n == 0 {
        return 0
    }
    try BFillMin(s, r, n)
    if s.nb < n {
        fail BSetErr(s, BBTruncated)
    }
    mask := (u64(1) << n) - 1
    v := Trunc[int](s.bb & mask)
    s.bb = s.bb >> n
    s.nb -= n
    return v
}

// BDropAlign verifies remaining bits in the current byte are zero and aligns.
BDropAlign(s: mut BState): ReadError!void {
    rem := s.nb & 7
    if rem > 0 {
        mask := (u64(1) << rem) - 1
        if (s.bb & mask) != 0 {
            fail BSetErr(s, BBCorrupt)
        }
        s.bb = s.bb >> rem
        s.nb -= rem
    }
}

// BConsumeAlignedByte reads 1 byte after alignment from buffered bits or r.
BConsumeAlignedByte(s: mut BState, r: mut Reader): ReadError!u8 {
    if s.nb >= 8 {
        b := Trunc[u8](s.bb & 0xFF)
        s.bb = s.bb >> 8
        s.nb -= 8
        return b
    }
    if !try BEnsureIn(s, r) {
        fail BSetErr(s, BBTruncated)
    }
    var b: u8 = 0
    if ib := &s.in_buf {
        b = ib[s.ip]
    }
    s.ip += 1
    return b
}

// BReadVlc decodes a resumable 1..256 variable-length integer (RFC 9.2).
BReadVlc(s: mut BState, r: mut Reader): ReadError!int {
    if s.vlc_step == 0 {
        b0 := try BReadBits(s, r, 1)
        if b0 == 0 {
            return 1
        }
        s.vlc_step = 1
    }
    if s.vlc_step == 1 {
        s.vlc_k = try BReadBits(s, r, 3)
        s.vlc_step = 2
    }
    extra := try BReadBits(s, r, s.vlc_k)
    s.vlc_step = 0
    return (1 << s.vlc_k) + extra + 1
}

// BAlphaBits returns the smallest integer width representing [0..alpha-1].
BAlphaBits(alpha: int): int {
    var b := 0
    var x := alpha - 1
    for x > 0 {
        b += 1
        x = x >> 1
    }
    return b
}

// BBitReverse reverses the bottom width bits of v (width in 1..15).
BBitReverse(v: int, width: int): int {
    var x := v
    var res := 0
    var i := 0
    for i < width {
        res = (res << 1) | (x & 1)
        x = x >> 1
        i += 1
    }
    return res
}

// BReplicate fills dst[off + idx], stepped by step up to size, with entry.
BReplicate(dst: mut []u32, off: int, idx: int, step: int, size: int, entry: u32) {
    var k := idx
    for k < size {
        dst[off + k] = entry
        k += step
    }
}

// BEnsurePool ensures s.pool has at least need additional slots past s.pool_used.
BEnsurePool(s: mut BState, need: int): ReadError!void {
    if s.pool_used + need <= s.pool_cap {
        return
    }
    var cap := if s.pool_cap == 0 { BInitialPoolCap } else { s.pool_cap }
    for cap < s.pool_used + need {
        cap = cap * 2
    }
    next := s.arena.Slice[u32](cap) else {
        fail BSetErr(s, BBOom)
    }
    if old := &s.pool {
        if s.pool_used > 0 {
            (mut next[0..s.pool_used]).CopyFrom(old[0..s.pool_used])
        }
    }
    s.pool = some(next)
    s.pool_cap = cap
}

BPoolSetZero(s: mut BState, start: int, count: int) {
    if p := mut s.pool {
        var i := 0
        for i < count {
            p[start + i] = 0
            i += 1
        }
    }
}

BPoolRep(s: mut BState, off: int, idx: int, step: int, size: int, entry: u32) {
    if p := mut s.pool {
        BReplicate(mut p[..], off, idx, step, size, entry)
    }
}

BPoolGet(s: &BState, idx: int): u32 {
    if p := &s.pool {
        return p[idx]
    }
    return 0
}

BPoolSet(s: mut BState, idx: int, v: u32) {
    if p := mut s.pool {
        p[idx] = v
    }
}

// BBuildTable builds a canonical Huffman table from s.ts_cl_lens (cl=true)
// or s.ts_lens (cl=false). Small trees (<= 8 bits) build a flat table; taller
// trees build an 8-bit root table with exact subtables.
BBuildTable(s: mut BState, alpha: int, is_cl: bool): ReadError!BTree {
    var bl_count: [16]int = [0; 16]
    var max_len := 0
    var nz := 0
    var only_sym := 0
    var sym := 0
    for sym < alpha {
        l := if is_cl { int(s.ts_cl_lens[sym]) } else { int(s.ts_lens[sym]) }
        if l > 0 {
            bl_count[l] += 1
            if l > max_len {
                max_len = l
            }
            nz += 1
            only_sym = sym
        }
        sym += 1
    }
    if nz == 0 {
        fail BSetErr(s, BBCorrupt)
    }
    if nz == 1 {
        return BTree(off: 0, root_bits: 0, single: only_sym)
    }
    var code := 0
    var next_code: [16]int = [0; 16]
    var bits := 1
    for bits <= 15 {
        code = (code + bl_count[bits - 1]) << 1
        next_code[bits] = code
        bits += 1
    }
    sym = 0
    for sym < alpha {
        l := if is_cl { int(s.ts_cl_lens[sym]) } else { int(s.ts_lens[sym]) }
        if l > 0 {
            s.ts_codes[sym] = Trunc[u16](next_code[l])
            next_code[l] += 1
        }
        sym += 1
    }
    root_bits := if max_len <= 8 { max_len } else { 8 }
    root_size := 1 << root_bits
    if is_cl {
        var j := 0
        for j < root_size {
            s.ts_cl_table[j] = 0
            j += 1
        }
        sym = 0
        for sym < alpha {
            l := int(s.ts_cl_lens[sym])
            if l > 0 {
                rev := BBitReverse(int(s.ts_codes[sym]), l)
                entry := Trunc[u32](l) | (Trunc[u32](sym) << 8)
                BReplicate(mut s.ts_cl_table[0..root_size], 0, rev, 1 << l, root_size, entry)
            }
            sym += 1
        }
        s.ts_cl_root_bits = root_bits
        s.ts_cl_single = 0
        return BTree(off: 0, root_bits: root_bits, single: 0)
    }
    root_off := s.pool_used
    try BEnsurePool(s, root_size)
    BPoolSetZero(s, root_off, root_size)
    s.pool_used += root_size
    if max_len <= 8 {
        sym = 0
        for sym < alpha {
            l := int(s.ts_lens[sym])
            if l > 0 {
                rev := BBitReverse(int(s.ts_codes[sym]), l)
                entry := Trunc[u32](l) | (Trunc[u32](sym) << 8)
                BPoolRep(s, root_off, rev, 1 << l, root_size, entry)
            }
            sym += 1
        }
        return BTree(off: root_off, root_bits: root_bits, single: 0)
    }
    var sub_bits: [256]int = [0; 256]
    sym = 0
    for sym < alpha {
        l := int(s.ts_lens[sym])
        if l > 0 && l <= 8 {
            rev := BBitReverse(int(s.ts_codes[sym]), l)
            entry := Trunc[u32](l) | (Trunc[u32](sym) << 8)
            BPoolRep(s, root_off, rev, 1 << l, 256, entry)
        } else if l > 8 {
            c := int(s.ts_codes[sym])
            r := BBitReverse(c >> (l - 8), 8)
            slen := l - 8
            if slen > sub_bits[r] {
                sub_bits[r] = slen
            }
        }
        sym += 1
    }
    var r := 0
    for r < 256 {
        sb := sub_bits[r]
        if sb > 0 {
            sub_sz := 1 << sb
            sub_off := s.pool_used
            try BEnsurePool(s, sub_sz)
            BPoolSetZero(s, sub_off, sub_sz)
            s.pool_used += sub_sz
            BPoolSet(s, root_off + r, Trunc[u32](15 + sb) | (Trunc[u32](sub_off - root_off) << 8))
        }
        r += 1
    }
    sym = 0
    for sym < alpha {
        l := int(s.ts_lens[sym])
        if l > 8 {
            c := int(s.ts_codes[sym])
            root_idx := BBitReverse(c >> (l - 8), 8)
            link := BPoolGet(&*s, root_off + root_idx)
            sb := Trunc[int](link & 0xFF) - 15
            sub_off := root_off + Trunc[int](link >> 8)
            rem := l - 8
            suf := c & ((1 << rem) - 1)
            rev_suf := BBitReverse(suf, rem)
            entry := Trunc[u32](rem) | (Trunc[u32](sym) << 8)
            BPoolRep(s, sub_off, rev_suf, 1 << rem, 1 << sb, entry)
        }
        sym += 1
    }
    return BTree(off: root_off, root_bits: 8, single: 0)
}

BLookupEntry(s: &BState, from_cl: bool, idx: int): u32 {
    if from_cl {
        return s.ts_cl_table[idx]
    }
    return BPoolGet(s, idx)
}

// BDecodeTable decodes one symbol from the pool tree (from_cl=false) or CL table.
BDecodeTable(s: mut BState, r: mut Reader, from_cl: bool, off: int, root_bits: int, single: int): ReadError!int {
    if root_bits == 0 {
        return single
    }
    try BFillMin(s, r, 15)
    mask := (u64(1) << root_bits) - 1
    entry := BLookupEntry(&*s, from_cl, off + Trunc[int](s.bb & mask))
    op := Trunc[int](entry & 0xFF)
    if op == 0 {
        fail BSetErr(s, BBCorrupt)
    }
    if op <= 15 {
        if op > s.nb {
            fail BSetErr(s, BBTruncated)
        }
        s.bb = s.bb >> op
        s.nb -= op
        return Trunc[int](entry >> 8)
    }
    sub_bits := op - 15
    sub_off := off + Trunc[int](entry >> 8)
    if s.nb <= 8 {
        fail BSetErr(s, BBTruncated)
    }
    sub_mask := (u64(1) << sub_bits) - 1
    se := BLookupEntry(&*s, from_cl, sub_off + Trunc[int]((s.bb >> 8) & sub_mask))
    sop := Trunc[int](se & 0xFF)
    if sop == 0 {
        fail BSetErr(s, BBCorrupt)
    }
    tot := 8 + sop
    if tot > s.nb {
        fail BSetErr(s, BBTruncated)
    }
    s.bb = s.bb >> tot
    s.nb -= tot
    return Trunc[int](se >> 8)
}

BDecodeSym(s: mut BState, r: mut Reader, t: BTree): ReadError!int {
    return try BDecodeTable(s, r, false, t.off, t.root_bits, t.single)
}

// BReadClVlc reads one code-length symbol length (0..5) per RFC 3.5 right-to-left table.
BReadClVlc(s: mut BState, r: mut Reader): ReadError!int {
    try BFillMin(s, r, 4)
    if s.nb < 2 {
        fail BSetErr(s, BBTruncated)
    }
    b2 := Trunc[int](s.bb & 3)
    if b2 != 3 {
        s.bb = s.bb >> 2
        s.nb -= 2
        if b2 == 0 {
            return 0
        }
        if b2 == 2 {
            return 3
        }
        return 4
    }
    if s.nb < 3 {
        fail BSetErr(s, BBTruncated)
    }
    if (s.bb & 4) == 0 {
        s.bb = s.bb >> 3
        s.nb -= 3
        return 2
    }
    if s.nb < 4 {
        fail BSetErr(s, BBTruncated)
    }
    v := if (s.bb & 8) == 0 { 1 } else { 5 }
    s.bb = s.bb >> 4
    s.nb -= 4
    return v
}

BStartTree(s: mut BState, alpha: int) {
    s.ts_state = BTsInit
    s.ts_alpha = alpha
    s.ts_sym_i = 0
}

// BStepTree advances parsing a simple or complex prefix code of ts_alpha symbols.
BStepTree(s: mut BState, r: mut Reader): ReadError!?BTree {
    for {
        if s.ts_state == BTsInit {
            hskip := try BReadBits(s, r, 2)
            if hskip == 1 {
                s.ts_state = BTsSimpleCount
                continue
            }
            var k := 0
            for k < 18 {
                s.ts_cl_lens[k] = 0
                k += 1
            }
            s.ts_cl_idx = hskip
            s.ts_cl_space = 32
            s.ts_cl_nz = 0
            s.ts_cl_last = 0
            s.ts_state = BTsClLens
            continue
        }
        if s.ts_state == BTsSimpleCount {
            nm1 := try BReadBits(s, r, 2)
            s.ts_nsym = nm1 + 1
            s.ts_sym_i = 0
            s.ts_alpha_bits = BAlphaBits(s.ts_alpha)
            s.ts_state = BTsSimpleSyms
            continue
        }
        if s.ts_state == BTsSimpleSyms {
            for s.ts_sym_i < s.ts_nsym {
                sym := try BReadBits(s, r, s.ts_alpha_bits)
                if sym >= s.ts_alpha {
                    fail BSetErr(s, BBCorrupt)
                }
                var k := 0
                for k < s.ts_sym_i {
                    if s.ts_syms[k] == sym {
                        fail BSetErr(s, BBCorrupt)
                    }
                    k += 1
                }
                s.ts_syms[s.ts_sym_i] = sym
                s.ts_sym_i += 1
            }
            if s.ts_nsym == 4 {
                s.ts_state = BTsSimpleSelect
                continue
            }
            if s.ts_nsym == 1 {
                s.ts_state = BTsIdle
                return some(BTree(off: 0, root_bits: 0, single: s.ts_syms[0]))
            }
            var j := 0
            for j < s.ts_alpha {
                s.ts_lens[j] = 0
                j += 1
            }
            if s.ts_nsym == 2 {
                s.ts_lens[s.ts_syms[0]] = 1
                s.ts_lens[s.ts_syms[1]] = 1
            } else {
                s.ts_lens[s.ts_syms[0]] = 1
                s.ts_lens[s.ts_syms[1]] = 2
                s.ts_lens[s.ts_syms[2]] = 2
            }
            t := try BBuildTable(s, s.ts_alpha, false)
            s.ts_state = BTsIdle
            return some(t)
        }
        if s.ts_state == BTsSimpleSelect {
            sel := try BReadBits(s, r, 1)
            var j := 0
            for j < s.ts_alpha {
                s.ts_lens[j] = 0
                j += 1
            }
            if sel == 0 {
                s.ts_lens[s.ts_syms[0]] = 2
                s.ts_lens[s.ts_syms[1]] = 2
                s.ts_lens[s.ts_syms[2]] = 2
                s.ts_lens[s.ts_syms[3]] = 2
            } else {
                s.ts_lens[s.ts_syms[0]] = 1
                s.ts_lens[s.ts_syms[1]] = 2
                s.ts_lens[s.ts_syms[2]] = 3
                s.ts_lens[s.ts_syms[3]] = 3
            }
            t := try BBuildTable(s, s.ts_alpha, false)
            s.ts_state = BTsIdle
            return some(t)
        }
        if s.ts_state == BTsClLens {
            for s.ts_cl_idx < 18 && s.ts_cl_space > 0 {
                v := try BReadClVlc(s, r)
                cl_sym := BrClOrder[s.ts_cl_idx]
                s.ts_cl_lens[cl_sym] = Trunc[u8](v)
                s.ts_cl_idx += 1
                if v > 0 {
                    s.ts_cl_nz += 1
                    s.ts_cl_last = cl_sym
                    s.ts_cl_space -= (32 >> v)
                    if s.ts_cl_space < 0 {
                        fail BSetErr(s, BBCorrupt)
                    }
                }
            }
            if s.ts_cl_nz == 0 || (s.ts_cl_nz >= 2 && s.ts_cl_space != 0) {
                fail BSetErr(s, BBCorrupt)
            }
            if s.ts_cl_nz == 1 {
                s.ts_cl_root_bits = 0
                s.ts_cl_single = s.ts_cl_last
            } else {
                _ = try BBuildTable(s, 18, true)
            }
            var j := 0
            for j < s.ts_alpha {
                s.ts_lens[j] = 0
                j += 1
            }
            s.ts_sym = 0
            s.ts_prev_len = 8
            s.ts_rep = 0
            s.ts_rep_code = 0
            s.ts_space = 32768
            s.ts_nz = 0
            s.ts_state = BTsSymLens
            continue
        }
        if s.ts_state == BTsSymLens {
            for s.ts_sym < s.ts_alpha && s.ts_space > 0 {
                code := try BDecodeTable(s, r, true, 0, s.ts_cl_root_bits, s.ts_cl_single)
                if code < 16 {
                    s.ts_rep = 0
                    s.ts_rep_code = 0
                    s.ts_lens[s.ts_sym] = Trunc[u8](code)
                    s.ts_sym += 1
                    if code > 0 {
                        s.ts_prev_len = code
                        s.ts_nz += 1
                        s.ts_space -= (32768 >> code)
                        if s.ts_space < 0 {
                            fail BSetErr(s, BBCorrupt)
                        }
                    }
                } else {
                    s.ts_pending = code
                    s.ts_state = BTsSymRepExtra
                    break
                }
            }
            if s.ts_state == BTsSymRepExtra {
                continue
            }
            if s.ts_nz < 2 || s.ts_space != 0 {
                fail BSetErr(s, BBCorrupt)
            }
            t := try BBuildTable(s, s.ts_alpha, false)
            s.ts_state = BTsIdle
            return some(t)
        }
        if s.ts_state == BTsSymRepExtra {
            if s.ts_pending == 16 {
                extra := try BReadBits(s, r, 2)
                old := if s.ts_rep_code == 16 { s.ts_rep } else { 0 }
                nr := if old > 0 { 4 * (old - 2) + 3 + extra } else { 3 + extra }
                delta := nr - old
                s.ts_rep = nr
                s.ts_rep_code = 16
                if s.ts_sym + delta > s.ts_alpha {
                    fail BSetErr(s, BBCorrupt)
                }
                var j := 0
                for j < delta {
                    s.ts_lens[s.ts_sym] = Trunc[u8](s.ts_prev_len)
                    s.ts_sym += 1
                    s.ts_nz += 1
                    s.ts_space -= (32768 >> s.ts_prev_len)
                    if s.ts_space < 0 {
                        fail BSetErr(s, BBCorrupt)
                    }
                    j += 1
                }
            } else {
                extra := try BReadBits(s, r, 3)
                old := if s.ts_rep_code == 17 { s.ts_rep } else { 0 }
                nr := if old > 0 { 8 * (old - 2) + 3 + extra } else { 3 + extra }
                delta := nr - old
                s.ts_rep = nr
                s.ts_rep_code = 17
                if s.ts_sym + delta > s.ts_alpha {
                    fail BSetErr(s, BBCorrupt)
                }
                s.ts_sym += delta
            }
            s.ts_state = BTsSymLens
            continue
        }
        return none
    }
}

BInverseMtf(v: mut []u8) {
    var mtf: [256]u8 = [0; 256]
    var i := 0
    for i < 256 {
        mtf[i] = Trunc[u8](i)
        i += 1
    }
    n := v.Len()
    i = 0
    for i < n {
        idx := int(v[i])
        val := mtf[idx]
        v[i] = val
        var j := idx
        for j > 0 {
            mtf[j] = mtf[j - 1]
            j -= 1
        }
        mtf[0] = val
        i += 1
    }
}

BCmapSet(s: mut BState, is_dist: bool, idx: int, v: u8) {
    if is_dist {
        if cm := mut s.cmap_d {
            cm[idx] = v
        }
    } else {
        if cm := mut s.cmap_l {
            cm[idx] = v
        }
    }
}

BCmapGet(s: &BState, is_dist: bool, idx: int): u8 {
    if is_dist {
        if cm := &s.cmap_d {
            return cm[idx]
        }
    } else {
        if cm := &s.cmap_l {
            return cm[idx]
        }
    }
    return 0
}

BStartCmap(s: mut BState, size: int, ntrees: int) {
    s.cm_state = BCmRleFlag
    s.cm_size = size
    s.cm_ntrees = ntrees
    s.cm_rle_max = 0
    s.cm_idx = 0
}

// BStepCmap advances decoding the literal or distance context map.
BStepCmap(s: mut BState, r: mut Reader, is_dist: bool): ReadError!bool {
    for {
        if s.cm_state == BCmRleFlag {
            use_rle := try BReadBits(s, r, 1)
            if use_rle == 0 {
                s.cm_rle_max = 0
                BStartTree(s, s.cm_ntrees)
                s.cm_state = BCmTree
                continue
            }
            s.cm_state = BCmRleVal
            continue
        }
        if s.cm_state == BCmRleVal {
            rm1 := try BReadBits(s, r, 4)
            s.cm_rle_max = rm1 + 1
            BStartTree(s, s.cm_ntrees + s.cm_rle_max)
            s.cm_state = BCmTree
            continue
        }
        if s.cm_state == BCmTree {
            if t := try BStepTree(s, r) {
                s.cm_tree = t
                s.cm_state = BCmSyms
            }
            continue
        }
        if s.cm_state == BCmSyms {
            for s.cm_idx < s.cm_size {
                sym := try BDecodeSym(s, r, s.cm_tree)
                if sym == 0 {
                    BCmapSet(s, is_dist, s.cm_idx, 0)
                    s.cm_idx += 1
                } else if sym <= s.cm_rle_max {
                    s.cm_sym = sym
                    s.cm_state = BCmRleExtra
                    break
                } else {
                    BCmapSet(s, is_dist, s.cm_idx, Trunc[u8](sym - s.cm_rle_max))
                    s.cm_idx += 1
                }
            }
            if s.cm_state == BCmRleExtra {
                continue
            }
            s.cm_state = BCmImtf
            continue
        }
        if s.cm_state == BCmRleExtra {
            extra := try BReadBits(s, r, s.cm_sym)
            reps := (1 << s.cm_sym) + extra
            if s.cm_idx + reps > s.cm_size {
                fail BSetErr(s, BBCorrupt)
            }
            var j := 0
            for j < reps {
                BCmapSet(s, is_dist, s.cm_idx, 0)
                s.cm_idx += 1
                j += 1
            }
            s.cm_state = BCmSyms
            continue
        }
        if s.cm_state == BCmImtf {
            imtf := try BReadBits(s, r, 1)
            if imtf != 0 {
                if is_dist {
                    if cm := mut s.cmap_d {
                        BInverseMtf(mut cm[0..s.cm_size])
                    }
                } else {
                    if cm := mut s.cmap_l {
                        BInverseMtf(mut cm[0..s.cm_size])
                    }
                }
            }
            s.cm_state = BCmIdle
            return true
        }
        return true
    }
}

// BStepSwitch advances reading a block switch command for cat (0=L, 1=I, 2=D).
BStepSwitch(s: mut BState, r: mut Reader): ReadError!void {
    cat := s.sw_cat
    if s.sw_step == 0 {
        sym := try BDecodeSym(s, r, s.btype_trees[cat])
        var nb := 0
        if sym == 0 {
            nb = s.bprev[cat]
        } else if sym == 1 {
            nb = s.btype[cat] + 1
            if nb >= s.nbltypes[cat] {
                nb = 0
            }
        } else {
            nb = sym - 2
            if nb >= s.nbltypes[cat] {
                fail BSetErr(s, BBCorrupt)
            }
        }
        s.bprev[cat] = s.btype[cat]
        s.btype[cat] = nb
        s.sw_step = 1
    }
    if s.sw_step == 1 {
        s.sw_sym = try BDecodeSym(s, r, s.blen_trees[cat])
        s.sw_step = 2
    }
    extra := try BReadBits(s, r, int(BrBlkExtra[s.sw_sym]))
    s.blen[cat] = BrBlkBase[s.sw_sym] + extra
    s.sw_active = false
    s.sw_step = 0
}

// BSwitchDue reports whether the current block of category cat (0=L, 1=I,
// 2=D) is used up, so a block switch command precedes its next symbol. A
// category with one block type has no block switch codes: its single block
// spans the whole meta-block, however many symbols it holds, so its count is
// never consulted.
BSwitchDue(s: &BState, cat: int): bool {
    return s.nbltypes[cat] > 1 && s.blen[cat] == 0 && !s.sw_active
}

BStartSwitch(s: mut BState, cat: int) {
    s.sw_active = true
    s.sw_step = 0
    s.sw_cat = cat
}

// BEnsureWin ensures s.win can hold at least need_add additional bytes before wrapping.
BEnsureWin(s: mut BState, need_add: int): ReadError!void {
    if s.win_cap == s.win_max && s.win_cap > 0 {
        return
    }
    if s.total_written + need_add <= s.win_cap {
        return
    }
    var nc := if s.win_cap == 0 { BInitialWinCap } else { s.win_cap }
    for nc < s.total_written + need_add && nc < s.win_max {
        nc = nc * 2
    }
    if nc > s.win_max {
        nc = s.win_max
    }
    next := s.arena.Slice[u8](nc) else {
        fail BSetErr(s, BBOom)
    }
    if old := &s.win {
        if s.total_written > 0 {
            (mut next[0..s.total_written]).CopyFrom(old[0..s.total_written])
        }
    }
    s.win = some(next)
    s.win_cap = nc
}

// BContextIdL computes the 0..63 literal context ID from p1 and p2 (RFC 7.1).
BContextIdL(mode: u8, p1: u8, p2: u8): int {
    m := int(mode)
    if m == 0 {
        return int(p1 & 0x3F)
    }
    if m == 1 {
        return int(p1 >> 2)
    }
    if m == 2 {
        return int(BrLut0[int(p1)] | BrLut1[int(p2)])
    }
    return (int(BrLut2[int(p1)]) << 3) | int(BrLut2[int(p2)])
}

BEmitByte(s: mut BState, b: u8, dst: mut []u8, dst_off: int) {
    dst[dst_off] = b
    pos := s.total_written & (s.win_cap - 1)
    if w := mut s.win {
        w[pos] = b
    }
    s.p2 = s.p1
    s.p1 = b
    s.total_written += 1
    s.mb_written += 1
}

BWinGet(s: &BState, idx: int): u8 {
    if w := &s.win {
        return w[idx]
    }
    return 0
}

BTreeGet(s: &BState, idx: int): BTree {
    if ts := &s.trees {
        return ts[idx]
    }
    return BEmptyTree()
}

BTreeSet(s: mut BState, idx: int, t: BTree) {
    if ts := mut s.trees {
        ts[idx] = t
    }
}

BInitWindowSpec(s: mut BState, wbits: int): ReadError!void {
    ws := (1 << wbits) - 16
    if ws > s.win_limit {
        fail BSetErr(s, BBTooLarge)
    }
    s.wsize = ws
    s.win_max = 1 << wbits
    s.phase = BPMbStart
}

// BEnsureCmapCap ensures the literal or distance context map holds at
// least need entries, growing as BEnsureTreeCap does up to the 64 literal
// or 4 distance contexts of 256 block types.
BEnsureCmapCap(s: mut BState, is_dist: bool, need: int): ReadError!void {
    have := if is_dist { s.cmap_d_cap } else { s.cmap_l_cap }
    if have >= need {
        return
    }
    cap := BGrowCap(have, need, if is_dist { 4 * 256 } else { 64 * 256 })
    next := s.arena.Slice[u8](cap) else {
        fail BSetErr(s, BBOom)
    }
    if is_dist {
        s.cmap_d = some(next)
        s.cmap_d_cap = cap
    } else {
        s.cmap_l = some(next)
        s.cmap_l_cap = cap
    }
}

// BEnsureTreeCap ensures s.trees holds at least need descriptors. It
// grows to twice the old capacity or need, whichever is more, up to the
// 768 a meta-block can declare, so meta-blocks that each declare more
// trees leave at most twice the largest array in the arena.
BEnsureTreeCap(s: mut BState, need: int): ReadError!void {
    if s.trees_cap >= need {
        return
    }
    cap := BGrowCap(s.trees_cap, need, BMaxTrees)
    next := s.arena.Slice[BTree](cap) else {
        fail BSetErr(s, BBOom)
    }
    s.trees = some(next)
    s.trees_cap = cap
}

// BGrowCap is the capacity a buffer of cap entries grows to for need:
// twice cap or need, whichever is more, but at most max when need is.
BGrowCap(cap: int, need: int, max: int): int {
    var c := 2 * cap
    if c < need {
        c = need
    }
    if c > max && need <= max {
        c = max
    }
    return c
}

BFinishMetaBlock(s: mut BState) {
    s.phase = if s.is_last { BPTailAlign } else { BPMbStart }
}

// BStepUncompCopy copies raw literal bytes from an uncompressed meta-block.
BStepUncompCopy(s: mut BState, r: mut Reader, dst: mut []u8, dp: mut int): ReadError!bool {
    dcap := dst.Len()
    for s.mb_written < s.mlen {
        if *dp == dcap {
            return true
        }
        rem := s.mlen - s.mb_written
        avail := dcap - *dp
        take := if rem < avail { rem } else { avail }
        try BEnsureWin(s, take)
        var i := 0
        for i < take {
            b := try BConsumeAlignedByte(s, r)
            BEmitByte(s, b, dst, *dp)
            *dp += 1
            i += 1
        }
    }
    s.phase = BPMbStart
    return false
}

// BStepHeader advances meta-block header parsing after MNIBBLES > 0.
BStepHeader(s: mut BState, r: mut Reader): ReadError!void {
    if s.phase == BPHdrCat {
        for s.hdr_cat < 3 {
            cat := s.hdr_cat
            if s.hdr_sub == 0 {
                nb := try BReadVlc(s, r)
                s.nbltypes[cat] = nb
                s.btype[cat] = 0
                s.bprev[cat] = 1
                if nb == 1 {
                    // One block type: no switch codes follow, and BSwitchDue
                    // never ends this block.
                    s.blen[cat] = 16777216
                    s.hdr_cat += 1
                    continue
                }
                BStartTree(s, nb + 2)
                s.hdr_sub = 1
            }
            if s.hdr_sub == 1 {
                if t := try BStepTree(s, r) {
                    s.btype_trees[cat] = t
                    BStartTree(s, 26)
                    s.hdr_sub = 2
                } else {
                    continue
                }
            }
            if s.hdr_sub == 2 {
                if t := try BStepTree(s, r) {
                    s.blen_trees[cat] = t
                    s.hdr_sub = 3
                } else {
                    continue
                }
            }
            if s.hdr_sub == 3 {
                s.sw_sym = try BDecodeSym(s, r, s.blen_trees[cat])
                s.hdr_sub = 4
            }
            extra := try BReadBits(s, r, int(BrBlkExtra[s.sw_sym]))
            s.blen[cat] = BrBlkBase[s.sw_sym] + extra
            s.hdr_sub = 0
            s.hdr_cat += 1
        }
        s.phase = BPHdrDistParams
        return
    }
    if s.phase == BPHdrDistParams {
        v := try BReadBits(s, r, 6)
        s.npostfix = v & 3
        s.ndirect = (v >> 2) << s.npostfix
        s.dist_alpha = 16 + s.ndirect + (48 << s.npostfix)
        s.cmode_i = 0
        s.phase = BPHdrCmodes
        return
    }
    if s.phase == BPHdrCmodes {
        for s.cmode_i < s.nbltypes[0] {
            m := try BReadBits(s, r, 2)
            s.cmode[s.cmode_i] = Trunc[u8](m)
            s.cmode_i += 1
        }
        s.phase = BPHdrNTreesL
        return
    }
    if s.phase == BPHdrNTreesL {
        nt := try BReadVlc(s, r)
        s.ntrees_l = nt
        cm_sz := 64 * s.nbltypes[0]
        try BEnsureCmapCap(s, false, cm_sz)
        if nt == 1 {
            if cm := mut s.cmap_l {
                var j := 0
                for j < cm_sz {
                    cm[j] = 0
                    j += 1
                }
            }
            s.phase = BPHdrNTreesD
        } else {
            BStartCmap(s, cm_sz, nt)
            s.phase = BPHdrCmapL
        }
        return
    }
    if s.phase == BPHdrCmapL {
        done := try BStepCmap(s, r, false)
        if done {
            s.phase = BPHdrNTreesD
        }
        return
    }
    if s.phase == BPHdrNTreesD {
        nt := try BReadVlc(s, r)
        s.ntrees_d = nt
        cm_sz := 4 * s.nbltypes[2]
        try BEnsureCmapCap(s, true, cm_sz)
        if nt == 1 {
            if cm := mut s.cmap_d {
                var j := 0
                for j < cm_sz {
                    cm[j] = 0
                    j += 1
                }
            }
            s.tree_total = s.ntrees_l + s.nbltypes[1] + s.ntrees_d
            s.tree_idx = 0
            try BEnsureTreeCap(s, s.tree_total)
            BStartTree(s, 256)
            s.phase = BPHdrTrees
        } else {
            BStartCmap(s, cm_sz, nt)
            s.phase = BPHdrCmapD
        }
        return
    }
    if s.phase == BPHdrCmapD {
        done := try BStepCmap(s, r, true)
        if done {
            s.tree_total = s.ntrees_l + s.nbltypes[1] + s.ntrees_d
            s.tree_idx = 0
            try BEnsureTreeCap(s, s.tree_total)
            BStartTree(s, 256)
            s.phase = BPHdrTrees
        }
        return
    }
    for s.tree_idx < s.tree_total {
        if t := try BStepTree(s, r) {
            BTreeSet(s, s.tree_idx, t)
            s.tree_idx += 1
            if s.tree_idx < s.tree_total {
                alpha := if s.tree_idx < s.ntrees_l {
                    256
                } else if s.tree_idx < s.ntrees_l + s.nbltypes[1] {
                    704
                } else {
                    s.dist_alpha
                }
                BStartTree(s, alpha)
            }
        }
    }
    s.phase = BPDataIaC
}

// BStepStreamAndMb handles stream WBITS and meta-block framing headers.
BStepStreamAndMb(s: mut BState, r: mut Reader, dst: mut []u8, dp: mut int): ReadError!bool {
    if s.phase == BPWbits0 {
        b0 := try BReadBits(s, r, 1)
        if b0 == 0 {
            try BInitWindowSpec(s, 16)
        } else {
            s.phase = BPWbits1
        }
        return false
    }
    if s.phase == BPWbits1 {
        v := try BReadBits(s, r, 3)
        if v != 0 {
            try BInitWindowSpec(s, 17 + v)
        } else {
            s.phase = BPWbits2
        }
        return false
    }
    if s.phase == BPWbits2 {
        v := try BReadBits(s, r, 3)
        if v == 1 {
            fail BSetErr(s, BBCorrupt)
        }
        wb := if v == 0 { 17 } else { 8 + v }
        try BInitWindowSpec(s, wb)
        return false
    }
    if s.phase == BPMbStart {
        s.is_last = (try BReadBits(s, r, 1)) != 0
        s.phase = if s.is_last { BPMbEmptyFlag } else { BPMbMnibbles }
        return false
    }
    if s.phase == BPMbEmptyFlag {
        empty := try BReadBits(s, r, 1)
        s.phase = if empty != 0 { BPTailAlign } else { BPMbMnibbles }
        return false
    }
    if s.phase == BPMbMnibbles {
        m := try BReadBits(s, r, 2)
        if m == 3 {
            s.mnibbles = 0
            s.phase = BPMbMetaFlags
        } else {
            s.mnibbles = 4 + m
            s.phase = BPMbMlen
        }
        return false
    }
    if s.phase == BPMbMetaFlags {
        f := try BReadBits(s, r, 3)
        if (f & 1) != 0 {
            fail BSetErr(s, BBCorrupt)
        }
        s.mskip_bytes = f >> 1
        if s.mskip_bytes == 0 {
            s.mskip_len = 0
            s.phase = BPMbMetaAlign
        } else {
            s.phase = BPMbMetaLen
        }
        return false
    }
    if s.phase == BPMbMetaLen {
        v := try BReadBits(s, r, s.mskip_bytes * 8)
        if s.mskip_bytes > 1 && (v >> ((s.mskip_bytes - 1) * 8)) == 0 {
            fail BSetErr(s, BBCorrupt)
        }
        s.mskip_len = v + 1
        s.phase = BPMbMetaAlign
        return false
    }
    if s.phase == BPMbMetaAlign {
        try BDropAlign(s)
        s.phase = BPMbMetaSkip
        return false
    }
    if s.phase == BPMbMetaSkip {
        for s.mskip_len > 0 {
            _ = try BConsumeAlignedByte(s, r)
            s.mskip_len -= 1
        }
        s.phase = if s.is_last { BPDone } else { BPMbStart }
        return false
    }
    if s.phase == BPMbMlen {
        v := try BReadBits(s, r, s.mnibbles * 4)
        if s.mnibbles > 4 && ((v >> ((s.mnibbles - 1) * 4)) & 15) == 0 {
            fail BSetErr(s, BBCorrupt)
        }
        s.mlen = v + 1
        s.mb_written = 0
        if s.is_last {
            s.pool_used = 0
            s.hdr_cat = 0
            s.hdr_sub = 0
            s.phase = BPHdrCat
        } else {
            s.phase = BPMbUncompFlag
        }
        return false
    }
    if s.phase == BPMbUncompFlag {
        u := try BReadBits(s, r, 1)
        if u != 0 {
            s.phase = BPMbUncompAlign
        } else {
            s.pool_used = 0
            s.hdr_cat = 0
            s.hdr_sub = 0
            s.phase = BPHdrCat
        }
        return false
    }
    if s.phase == BPMbUncompAlign {
        try BDropAlign(s)
        s.phase = BPMbUncompCopy
        return false
    }
    return try BStepUncompCopy(s, r, dst, dp)
}

// BPrepareCopy resolves backward copy vs static dictionary lookup after dist is known.
BPrepareCopy(s: mut BState, push_dist: bool): ReadError!void {
    max_b := if s.total_written < s.wsize { s.total_written } else { s.wsize }
    if s.dist <= max_b {
        if push_dist {
            s.dist_rb[s.rb_idx & 3] = s.dist
            s.rb_idx = (s.rb_idx + 1) & 3
        }
        if s.clen > s.mlen - s.mb_written {
            fail BSetErr(s, BBCorrupt)
        }
        s.rem_copy = s.clen
        s.copy_dist = s.dist
        s.phase = BPDataBackCopy
        return
    }
    if s.clen < 4 || s.clen > 24 {
        fail BSetErr(s, BBCorrupt)
    }
    word_id := s.dist - (max_b + 1)
    ndb := int(BrNdBits[s.clen])
    idx := word_id & ((1 << ndb) - 1)
    tid := word_id >> ndb
    if tid > 120 {
        fail BSetErr(s, BBCorrupt)
    }
    xlen := BrApplyTransform(BrDictWord(s.clen, idx), tid, mut s.xform_buf[..])
    if xlen > s.mlen - s.mb_written {
        fail BSetErr(s, BBCorrupt)
    }
    s.xform_len = xlen
    s.xform_off = 0
    s.phase = BPDataDictCopy
}

// BStepCommand advances meta-block data decoding; returns true only when dst is full.
BStepCommand(s: mut BState, r: mut Reader, dst: mut []u8, dp: mut int): ReadError!bool {
    dcap := dst.Len()
    if s.phase == BPDataIaC {
        if BSwitchDue(&*s, 1) {
            BStartSwitch(s, 1)
        }
        if s.sw_active {
            try BStepSwitch(s, r)
        }
        s.blen[1] -= 1
        iac := try BDecodeSym(s, r, BTreeGet(&*s, s.ntrees_l + s.btype[1]))
        cell := iac >> 6
        s.ins_code = int(BrIacInsOff[cell]) + ((iac >> 3) & 7)
        s.copy_code = int(BrIacCopyOff[cell]) + (iac & 7)
        s.zero_dist = iac < 128
        s.phase = BPDataInsExtra
        return false
    }
    if s.phase == BPDataInsExtra {
        extra := try BReadBits(s, r, int(BrInsExtra[s.ins_code]))
        s.rem_lit = BrInsBase[s.ins_code] + extra
        s.phase = BPDataCopyExtra
        return false
    }
    if s.phase == BPDataCopyExtra {
        extra := try BReadBits(s, r, int(BrCopyExtra[s.copy_code]))
        s.clen = BrCopyBase[s.copy_code] + extra
        if s.rem_lit > s.mlen - s.mb_written {
            fail BSetErr(s, BBCorrupt)
        }
        s.phase = BPDataLitLoop
        return false
    }
    if s.phase == BPDataLitLoop {
        for s.rem_lit > 0 {
            if *dp == dcap {
                return true
            }
            if BSwitchDue(&*s, 0) {
                BStartSwitch(s, 0)
            }
            if s.sw_active {
                try BStepSwitch(s, r)
            }
            cid := BContextIdL(s.cmode[s.btype[0]], s.p1, s.p2)
            tid := int(BCmapGet(&*s, false, 64 * s.btype[0] + cid))
            lit := try BDecodeSym(s, r, BTreeGet(&*s, tid))
            s.blen[0] -= 1
            s.rem_lit -= 1
            try BEnsureWin(s, 1)
            BEmitByte(s, Trunc[u8](lit), dst, *dp)
            *dp += 1
        }
        if s.mb_written == s.mlen {
            BFinishMetaBlock(s)
            return false
        }
        if s.zero_dist {
            s.dist = s.dist_rb[(s.rb_idx - 1) & 3]
            try BPrepareCopy(s, false)
        } else {
            s.phase = BPDataDistSym
        }
        return false
    }
    if s.phase == BPDataDistSym {
        if BSwitchDue(&*s, 2) {
            BStartSwitch(s, 2)
        }
        if s.sw_active {
            try BStepSwitch(s, r)
        }
        s.blen[2] -= 1
        cid_d := if s.clen > 4 { 3 } else { s.clen - 2 }
        tid := int(BCmapGet(&*s, true, 4 * s.btype[2] + cid_d))
        dcode := try BDecodeSym(s, r, BTreeGet(&*s, s.ntrees_l + s.nbltypes[1] + tid))
        if dcode < 16 {
            if dcode < 4 {
                s.dist = s.dist_rb[(s.rb_idx - 1 - dcode) & 3]
            } else {
                slot := if dcode < 10 { s.rb_idx - 1 } else { s.rb_idx - 2 }
                s.dist = s.dist_rb[slot & 3] + BrShortDelta[dcode - 4]
            }
            if s.dist <= 0 {
                fail BSetErr(s, BBCorrupt)
            }
            try BPrepareCopy(s, dcode != 0)
            return false
        }
        if dcode < 16 + s.ndirect {
            s.dist = dcode - 15
            try BPrepareCopy(s, true)
            return false
        }
        dc := dcode - 16 - s.ndirect
        s.ndistbits = 1 + (dc >> (s.npostfix + 1))
        s.dist_hcode = dc >> s.npostfix
        s.dist_lcode = dc & ((1 << s.npostfix) - 1)
        s.phase = BPDataDistExtra
        return false
    }
    if s.phase == BPDataDistExtra {
        dextra := try BReadBits(s, r, s.ndistbits)
        off := ((2 + (s.dist_hcode & 1)) << s.ndistbits) - 4
        s.dist = ((off + dextra) << s.npostfix) + s.dist_lcode + s.ndirect + 1
        try BPrepareCopy(s, true)
        return false
    }
    if s.phase == BPDataBackCopy {
        if s.rem_copy > 0 {
            if *dp == dcap {
                return true
            }
            avail := dcap - *dp
            take := if s.rem_copy < avail { s.rem_copy } else { avail }
            try BEnsureWin(s, take)
            mask := s.win_cap - 1
            var j := 0
            for j < take {
                b := BWinGet(&*s, (s.total_written - s.copy_dist) & mask)
                BEmitByte(s, b, dst, *dp)
                *dp += 1
                j += 1
            }
            s.rem_copy -= take
            if s.rem_copy > 0 {
                return true
            }
        }
        if s.mb_written == s.mlen {
            BFinishMetaBlock(s)
        } else {
            s.phase = BPDataIaC
        }
        return false
    }
    // BPDataDictCopy
    if s.xform_off < s.xform_len {
        if *dp == dcap {
            return true
        }
        avail := dcap - *dp
        rem := s.xform_len - s.xform_off
        take := if rem < avail { rem } else { avail }
        try BEnsureWin(s, take)
        var j := 0
        for j < take {
            BEmitByte(s, s.xform_buf[s.xform_off], dst, *dp)
            s.xform_off += 1
            *dp += 1
            j += 1
        }
        if s.xform_off < s.xform_len {
            return true
        }
    }
    if s.mb_written == s.mlen {
        BFinishMetaBlock(s)
    } else {
        s.phase = BPDataIaC
    }
    return false
}

// BrotliFill is the FilterPort fill function driving decompression into dst.
BrotliFill(s: mut BState, r: mut Reader, dst: mut []u8): ReadError!int {
    BTakeIn(s)
    if s.bad != BBOk {
        fail ReadError
    }
    var dp := 0
    for {
        if s.phase == BPDone {
            return dp
        }
        if s.phase == BPTailAlign {
            try BDropAlign(s)
            s.phase = BPDone
            return dp
        }
        var dst_full := false
        if s.phase <= BPMbUncompCopy {
            dst_full = try BStepStreamAndMb(s, r, dst, mut dp)
        } else if s.phase <= BPHdrTrees {
            try BStepHeader(s, r)
        } else {
            dst_full = try BStepCommand(s, r, dst, mut dp)
        }
        if dst_full {
            return dp
        }
    }
}
