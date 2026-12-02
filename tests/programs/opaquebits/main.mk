// Why: an opaque C union's getters read bytes that safe code writes through
// another member's setter, so they must return no value with unchecked bits.
// What: the run test of o.U's and o.P's getters: a bool read from a byte
// holding 2, an array of bool read as bytes, and a function pointer read as
// its address, aligned (U) and at alignment 1 (P).
// How: the safe part writes and reads members; only the C calls and the
// addresses' conversion to a fn sit in unsafe blocks. It prints
// "true 2 42 43 true 11" in dev and release, on both targets
// (opaquebits.cases).
import c.o
import std.raw

export Main(sys: &System): WriteError!void {
    var u := o.U(bytes: [0])
    u.SetI(0x0000000002000002)
    b := u.B()
    bs := u.Bs()
    third := bs[3]
    var made := u
    var packed := o.P(bytes: [0; 9])
    unsafe "o_make and o_make_packed are plain C" {
        made = o.o_make()
        packed = o.o_make_packed()
    }
    packed.SetC([7, 0, 0, 0, 0, 0, 0, 0, 0])
    packed_b := packed.B()
    unsafe "o_make_packed wrote add1 at byte 0 of packed; SetC overwrote it" {
        packed = o.o_make_packed()
    }
    addr := made.Cb()
    packed_addr := packed.Cb()
    var via_fn: i32 = 0
    var via_c: i32 = 0
    var via_packed: i32 = 0
    unsafe "addr and packed_addr are add1, which takes and returns an int" {
        f := raw.FnFromAddr[o.CbT](addr) else {
            return
        }
        g := raw.FnFromAddr[o.CbT](packed_addr) else {
            return
        }
        via_fn = f(41)
        via_c = o.o_call(made, 42)
        via_packed = g(10)
    }
    try sys.Print("{b} {third} {via_fn} {via_c} {packed_b} {via_packed}\n",
        (b: b, third: third, via_fn: via_fn, via_c: via_c, packed_b: packed_b, via_packed: via_packed))
}
