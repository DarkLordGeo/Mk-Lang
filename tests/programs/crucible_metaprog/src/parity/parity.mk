// Comptime (eval) vs runtime parity suite exercising:
// - fields(mut x), fields(&a, &b), fields(mut a, &b), fields(&a, mut b), fields(mut a, mut b)
// - 16B ?str / ?[]u8 (some("") vs none, some([]) vs none)
// - 2-variant niche enums in both variant orders (str, []u8, &i64)
// - 3-register E!str / E![]u8 error chains
// - Slice.Sort and coll.SmallList[T, 4]
// - std.text.wtf8 (FromUtf16, ToUtf16, Concat, Join, ToUtf8Lossy, NormalizeWtf8)

import std.coll
import std.text
import std.text.wtf8

Mix64(h: u64, v: u64): u64 {
    return ((h ^ v) *% 1099511628211) ^ (v >> 17)
}

MixBytes(h: u64, bs: []u8): u64 {
    var acc := h
    for b in bs {
        acc = (acc ^ u64(b)) *% 1099511628211
    }
    return acc
}

interface MixField {
    Score(&self): u64
    Bump(mut self, delta: u64)
}

struct ScalarBox {
    v: u64
}

impl MixField for ScalarBox {
    Score(&self): u64 { return self.v }
    Bump(mut self, delta: u64) { self.v = self.v +% delta }
}

impl MixField for u64 {
    Score(&self): u64 { return *self }
    Bump(mut self, delta: u64) { *self = *self +% delta }
}

impl MixField for str {
    Score(&self): u64 { return MixBytes(2166136261, self.AsBytes()) }
    Bump(mut self, delta: u64) { _ = delta }
}

struct PairFields {
    a: ScalarBox
    label: str
    b: u64
}

WalkMut[T: Fields[MixField] + Plain](x: mut T, delta: u64): u64 {
    var h: u64 = 0x9E37_79B9_7F4A_7C15
    for name, f in fields(mut *x) {
        h = MixBytes(h, name.AsBytes())
        f.Bump(delta)
        h = Mix64(h, f.Score())
    }
    return h
}

WalkLockstep[T: Fields[MixField] + Plain](a: mut T, b: mut T): u64 {
    var h: u64 = 0x517CC1B7_27220A95
    for name, fa, fb in fields(&*a, &*b) {
        h = MixBytes(h, name.AsBytes())
        h = Mix64(h, fa.Score() ^ (fb.Score() << 1))
    }
    for _, fa, fb in fields(mut *a, &*b) {
        fa.Bump(fb.Score() & 0xFF)
        h = Mix64(h, fa.Score())
    }
    for _, fa, fb in fields(&*a, mut *b) {
        fb.Bump((fa.Score() & 0x7F) + 3)
        h = Mix64(h, fb.Score())
    }
    for _, fa, fb in fields(mut *a, mut *b) {
        va := fa.Score()
        vb := fb.Score()
        fa.Bump(11)
        fb.Bump(19)
        h = Mix64(h, va +% vb +% fa.Score() +% fb.Score())
    }
    return h
}

RunFieldsSuite(): u64 {
    var p1 := PairFields(a: ScalarBox(v: 100), label: "lux", b: 25)
    var p2 := PairFields(a: ScalarBox(v: 200), label: "mk", b: 75)
    var h := WalkMut(mut p1, 13)
    h = Mix64(h, WalkMut(mut p2, 29))
    h = Mix64(h, WalkLockstep(mut p1, mut p2))
    h = Mix64(h, p1.a.v ^ p2.b)
    return h
}

EchoOptStr(x: ?str): ?str {
    return x
}

EchoOptSlice(x: ?[]u8): ?[]u8 {
    return x
}

ScoreOptStr(x: ?str): u64 {
    if s := x {
        return MixBytes(0xCAFE_0001, s.AsBytes()) ^ Cast[u64](s.Len() + 17)
    }
    return 0xDEAD_0002
}

ScoreOptSlice(x: ?[]u8): u64 {
    if bs := x {
        return MixBytes(0xCAFE_0003, bs) ^ Cast[u64](bs.Len() + 31)
    }
    return 0xDEAD_0004
}

RunOpt16BSuite(a: &Arena): u64 {
    var h: u64 = 0x1234_5678_9ABC_DEF0
    var strs: [5]?str = [
        EchoOptStr(some("")),
        EchoOptStr(none),
        EchoOptStr(some("ecma")),
        EchoOptStr(some("")),
        none,
    ]
    for i in 0..5 {
        s := strs[i]
        is_s := if s.IsSome() { u64(1) } else { u64(0) }
        is_n := if s.IsNone() { u64(1) } else { u64(0) }
        h = Mix64(h, (is_s << 8) | is_n)
        h = Mix64(h, ScoreOptStr(s))
    }
    if strs[0].IsNone() || !strs[0].IsSome() || strs[1].IsSome() {
        Panic("crucible_metaprog: 16B ?str some(\"\") vs none parity failure")
    }

    empty_buf := a.Slice[u8](0).Must()
    non_empty := "abcd".AsBytes()
    var sls: [4]?[]u8 = [
        EchoOptSlice(some(empty_buf[..])),
        EchoOptSlice(none),
        EchoOptSlice(some(non_empty)),
        some(empty_buf[0..0]),
    ]
    for i in 0..4 {
        bs := sls[i]
        tag := if bs.IsSome() { Cast[u64](10 + i) } else { Cast[u64](100 + i) }
        h = Mix64(h, tag ^ ScoreOptSlice(bs))
    }
    if sls[0].IsNone() || sls[1].IsSome() {
        Panic("crucible_metaprog: 16B ?[]u8 some([]) vs none parity failure")
    }
    return h
}

// 2-variant niche enums in BOTH variant orders:
enum NicheStrFirstEmpty {
    Empty = 3
    Carry(s: str)
}

enum NicheStrFirstPayload {
    Carry(s: str)
    Empty = 5
}

enum NicheSliceFirstNil {
    Nil = 7
    Span(xs: []u8)
}

enum NicheSliceFirstSpan {
    Span(xs: []u8)
    Nil = 9
}

enum NicheRefFirstMissing {
    Missing = 1
    Ref(p: &i64)
}

enum NicheRefFirstRef {
    Ref(p: &i64)
    Missing = 2
}

RunNicheSuite(a: &Arena): u64 {
    var h: u64 = 0x2468_ACE0_1357_9BDF
    empty_bs := a.Slice[u8](0).Must()

    var a_arr: [3]NicheStrFirstEmpty = [
        NicheStrFirstEmpty.Empty,
        NicheStrFirstEmpty.Carry(s: ""),
        NicheStrFirstEmpty.Carry(s: "hello"),
    ]
    var b_arr: [3]NicheStrFirstPayload = [
        NicheStrFirstPayload.Carry(s: ""),
        NicheStrFirstPayload.Empty,
        NicheStrFirstPayload.Carry(s: "world"),
    ]
    for i in 0..3 {
        v1 := match a_arr[i] {
            .Empty { u64(11) }
            .Carry(s) { MixBytes(23, s.AsBytes()) ^ Cast[u64](s.Len() + 1) }
        }
        v2 := match b_arr[i] {
            .Empty { u64(17) }
            .Carry(s) { MixBytes(29, s.AsBytes()) ^ Cast[u64](s.Len() + 2) }
        }
        h = Mix64(h, v1 ^ (v2 << 3))
    }

    var sa: [3]NicheSliceFirstNil = [NicheSliceFirstNil.Nil, NicheSliceFirstNil.Span(xs: empty_bs[..]), NicheSliceFirstNil.Span(xs: "xyz".AsBytes())]
    var sb: [3]NicheSliceFirstSpan = [NicheSliceFirstSpan.Span(xs: empty_bs[..]), NicheSliceFirstSpan.Nil, NicheSliceFirstSpan.Span(xs: "w".AsBytes())]
    for i in 0..3 {
        va := match sa[i] {
            .Nil { u64(41) }
            .Span(xs) { MixBytes(53, xs) ^ Cast[u64](xs.Len() + 5) }
        }
        vb := match sb[i] {
            .Nil { u64(61) }
            .Span(xs) { MixBytes(71, xs) ^ Cast[u64](xs.Len() + 7) }
        }
        h = Mix64(h, va +% vb)
    }

    x0: i64 = 12345
    x1: i64 = -99
    var ra: [2]NicheRefFirstMissing = [NicheRefFirstMissing.Missing, NicheRefFirstMissing.Ref(p: &x0)]
    var rb: [2]NicheRefFirstRef = [NicheRefFirstRef.Ref(p: &x1), NicheRefFirstRef.Missing]
    for i in 0..2 {
        va := match ra[i] {
            .Missing { u64(3) }
            .Ref(p) { Trunc[u64](*p) +% 1 }
        }
        vb := match rb[i] {
            .Missing { u64(5) }
            .Ref(p) { Trunc[u64](*p) +% 2 }
        }
        h = Mix64(h, va ^ vb)
    }
    return h
}

error EmptyPayErr
error CodePayErr(code: i64)
open type ChainErr = EmptyPayErr | CodePayErr

LeafStr(mode: int): ChainErr!str {
    if mode == 0 {
        return ""
    }
    if mode == 1 {
        return "ok-value"
    }
    if mode == 2 {
        fail EmptyPayErr
    }
    fail CodePayErr(code: -42)
}

MidStr(mode: int): ChainErr!str {
    s := try LeafStr(mode)
    if s.Len() == 0 {
        return ""
    }
    return s
}

LeafSlice(a: &Arena, mode: int): ChainErr|OutOfMemory![]u8 from a {
    if mode == 0 {
        return (try a.Slice[u8](0))[..]
    }
    if mode == 1 {
        b := try a.Slice[u8](3)
        b[0] = 0xAA
        b[1] = 0xBB
        b[2] = 0xCC
        return b[..]
    }
    fail CodePayErr(code: 777)
}

MidSlice(a: &Arena, mode: int): ChainErr|OutOfMemory![]u8 from a {
    bs := try LeafSlice(a, mode)
    return bs
}

RunError3RegSuite(a: &Arena): u64 {
    var h: u64 = 0x0F1E_2D3C_4B5A_6978
    for m in 0..4 {
        r: ChainErr!str = MidStr(m)
        val := r else e {
            tag := match e {
                EmptyPayErr { u64(501) }
                CodePayErr(code) { Trunc[u64](code) ^ 0xBEEF }
                _ { u64(999) }
            }
            h = Mix64(h, tag)
            "fallback"
        }
        h = MixBytes(h, val.AsBytes())
        h = Mix64(h, Cast[u64](val.Len() + m))
    }
    for m in 0..3 {
        rs: ChainErr|OutOfMemory![]u8 = MidSlice(a, m)
        got := rs else e {
            code := match e {
                CodePayErr(code) { Trunc[u64](code) }
                _ { u64(0) }
            }
            h = Mix64(h, code)
            "zz".AsBytes()
        }
        h = MixBytes(h, got)
        h = Mix64(h, Cast[u64](got.Len() * 13))
    }
    must_ok := MidStr(1).Must()
    h = MixBytes(h, must_ok.AsBytes())
    return h
}

struct SortRec {
    pri: i32
    sub: u32
    payload: u64
}

RunSortAndSmallListSuite(a: &Arena): u64 {
    var list := coll.SmallList[SortRec, 4].New(a)
    for i in 0..11 {
        pri := Trunc[i32]((i * 7 + 3) % 5) - 2
        sub := Trunc[u32](11 - i)
        pay := Cast[u64](i * 131 + 17)
        list.Push(SortRec(pri: pri, sub: sub, payload: pay)).Must()
    }
    if !list.IsSpilled() || list.Len() != 11 {
        Panic("crucible_metaprog: SmallList[SortRec, 4] spill check failed")
    }
    list.AsMutSlice().Sort(fn(lhs: &SortRec, rhs: &SortRec): bool {
        if lhs.pri != rhs.pri {
            return lhs.pri < rhs.pri
        }
        if lhs.sub != rhs.sub {
            return lhs.sub < rhs.sub
        }
        return lhs.payload < rhs.payload
    })
    if p0 := list.GetMut(0) {
        p0.payload ^= 0x55AA
    }
    var h: u64 = 0xFEED_FACE_CAFE_BABE
    for item in list.IterMut() {
        h = Mix64(h, Trunc[u64](i64(item.pri)) ^ (u64(item.sub) << 16))
        h = Mix64(h, item.payload)
    }
    popped := list.Pop().Must()
    h = Mix64(h, popped.payload)

    // Also sort scalar slice to exercise insertion/quicksort paths in eval & runtime.
    var nums: [8]i64 = [42, -7, 0, 19, -7, 100, 3, -99]
    (mut nums[..]).Sort(fn(x: &i64, y: &i64): bool { return *x < *y })
    for n in nums[..] {
        h = Mix64(h, Trunc[u64](n))
    }
    return h
}

RunWtf8Suite(a: &Arena): u64 {
    // Include ASCII, NFD combining acute, fullwidth ASCII, paired surrogate emoji, and lone high/low surrogates.
    var u1: [7]u16 = [0x0063, 0x0061, 0x0066, 0x0065, 0x0301, 0xD83D, 0x0021]
    var u2: [6]u16 = [0xFF2A, 0xFF33, 0xD83D, 0xDE00, 0xDC00, 0x0061]
    w1 := wtf8.FromUtf16(a, u1[..]).Must()
    w2 := wtf8.FromUtf16(a, u2[..]).Must()

    var forms: [4]text.Form = [text.Form.Nfc, text.Form.Nfd, text.Form.Nfkc, text.Form.Nfkd]
    var h: u64 = 0x3141_5926_5358_9793
    for f in forms {
        n1 := wtf8.NormalizeWtf8(a, w1, f).Must()
        n2 := wtf8.NormalizeWtf8(a, w2, f).Must()
        h = MixBytes(h, n1.AsBytes())
        h = MixBytes(h, n2.AsBytes())
        h = Mix64(h, Cast[u64](n1.Utf16Len() * 17 + n2.Utf16Len()))
        back1 := wtf8.ToUtf16(a, n1).Must()
        for cu in back1 {
            h = Mix64(h, u64(cu))
        }
    }
    var pair: [2]wtf8.Wtf8 = [w1, w2]
    joined := wtf8.Join(a, pair[..], wtf8.Wtf8.FromStr("::")).Must()
    concat := wtf8.Concat(a, w1, w2).Must()
    lossy := joined.ToUtf8Lossy(a).Must()
    h = MixBytes(h, concat.AsBytes())
    h = MixBytes(h, lossy.AsBytes())
    for cp in joined.CodePoints() {
        h = Mix64(h, u64(cp))
    }
    return h
}

export RunSuite(a: &Arena): u64 {
    var h: u64 = 0xCBF2_9CE4_8422_2325
    h = Mix64(h, RunFieldsSuite())
    h = Mix64(h, RunOpt16BSuite(a))
    h = Mix64(h, RunNicheSuite(a))
    h = Mix64(h, RunError3RegSuite(a))
    h = Mix64(h, RunSortAndSmallListSuite(a))
    h = Mix64(h, RunWtf8Suite(a))
    return h
}
