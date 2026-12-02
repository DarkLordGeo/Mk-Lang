// Moving semispace nursery GC using vm.Region, 0xDEADBEEF poisoning, and RootScope.
// Every 4th allocation triggers stop-and-copy relocation of all live rooted objects.

import std.raw
import std.runtime
import std.vm

const NurseryCap: int = 65536
const ObjMagic: u32 = 0x4A53564D // "JSVM"
export const PoisonWord: u32 = 0xDEADBEEF

// Header layout (24 bytes, 8-byte aligned):
// [0..4): magic (u32)
// [4..8): kind (u32)  -- 1 = Wtf8 string, 2 = Regex summary
// [8..12): len (u32)
// [12..16): hash (u32)
// [16..24): fwd (u64) -- 0 when live in active space; relocated addr during copy
const HdrBytes: int = 24

export const KindWtf8: u32 = 1
export const KindRegex: u32 = 2

export linear mut view struct Nursery {
    reg_a: vm.Region
    reg_b: vm.Region
    active_is_a: bool
    cap: int
    used: int
    allocs: int
    gc_count: int
    relocated: int
    poison_verified: int
}

Align8(n: int): int {
    return (n + 7) & ~7
}

MakeSpace(): vm.Region {
    unsafe "nursery allocates committed vm.Region semispaces" {
        var r := vm.Reserve(NurseryCap, vm.PageSize()).Must()
        r.Commit(0, NurseryCap).Must()
        return r
    }
}

export Nursery.New(): Nursery {
    a := MakeSpace()
    b := MakeSpace()
    return Nursery(
        reg_a: a,
        reg_b: b,
        active_is_a: true,
        cap: NurseryCap,
        used: 0,
        allocs: 0,
        gc_count: 0,
        relocated: 0,
        poison_verified: 0,
    )
}

export Nursery.Free(self) {
    Nursery(reg_a, reg_b, active_is_a: _, cap: _, used: _, allocs: _, gc_count: _, relocated: _, poison_verified: _) := self
    unsafe "releasing owned vm.Region semispaces" {
        reg_a.Release()
        reg_b.Release()
    }
}

Nursery.FromAddr(&self): uint {
    unsafe "reading Region.Base" {
        return if self.active_is_a { self.reg_a.Base() } else { self.reg_b.Base() }
    }
}

Nursery.ToAddr(&self): uint {
    unsafe "reading Region.Base" {
        return if self.active_is_a { self.reg_b.Base() } else { self.reg_a.Base() }
    }
}

export Nursery.Stats(&self): (allocs: int, gc_count: int, relocated: int, poison_verified: int) {
    return (allocs: self.allocs, gc_count: self.gc_count, relocated: self.relocated, poison_verified: self.poison_verified)
}

InRange(addr: u64, base: uint, size: int): bool {
    lo := u64(base)
    return addr >= lo && addr < lo + Cast[u64](size)
}

PoisonRange(base: uint, bytes: int) {
    words := bytes / 4
    unsafe "base holds at least bytes writable bytes inside committed vm.Region" {
        wp := raw.FromAddr[u32](base)
        for i in 0..words {
            raw.Write(raw.Offset(wp, i), PoisonWord)
        }
    }
}

export Nursery.VerifyLastPoison(&self): bool {
    if self.gc_count == 0 {
        return true
    }
    to_base := self.ToAddr()
    unsafe "inactive semispace holds NurseryCap committed bytes; first word was poisoned on flip" {
        return raw.Read(raw.FromAddr[u32](to_base)) == PoisonWord
    }
}

export ReadPoisonAt(addr: u64): u32 {
    unsafe "caller passes an address inside the poisoned inactive semispace" {
        return raw.Read(raw.FromAddr[u32](Trunc[uint](addr)))
    }
}

// Collect performs stop-and-copy relocation of all RootScope handles and poisons old space.
export Nursery.Collect(mut self, rs: &runtime.RootScope) {
    old_addr := self.FromAddr()
    new_addr := self.ToAddr()
    old_used := self.used
    cursor := Cell[int].New(0)
    moved := Cell[int].New(0)
    old_lo := u64(old_addr)
    new_lo := u64(new_addr)
    unsafe "every live slot of rs holds a nursery handle or a word outside from-space; the visitor writes only relocated handles" {
        rs.Visit(fn(slot: mut u64) {
            h := *slot
            if h < old_lo || h >= old_lo + Cast[u64](old_used) {
                return
            }
            unsafe "old_addr and new_addr are committed vm.Region semispaces; RootScope holds live handles" {
                new_ptr := raw.FromAddr[u8](new_addr)
                hp := raw.FromAddr[u8](Trunc[uint](h))
                fwd := raw.Read(raw.PtrCast[u8, u64](raw.Offset(hp, 16)))
                if fwd != 0 {
                    *slot = fwd
                    return
                }
                magic := raw.Read(raw.PtrCast[u8, u32](hp))
                if magic != ObjMagic {
                    raw.Fail(8, "crucible_jsvm: corrupt or poisoned nursery object during GC")
                }
                len := Cast[int](raw.Read(raw.PtrCast[u8, u32](raw.Offset(hp, 8))))
                total := Align8(HdrBytes + len)
                cur := cursor.Load()
                if cur + total > NurseryCap {
                    raw.Fail(8, "crucible_jsvm: nursery to-space overflow")
                }
                dst := raw.Offset(new_ptr, cur)
                raw.Copy(dst, hp, total)
                raw.Write(raw.PtrCast[u8, u64](raw.Offset(dst, 16)), 0)
                reloc := new_lo + Cast[u64](cur)
                raw.Write(raw.PtrCast[u8, u64](raw.Offset(hp, 16)), reloc)
                *slot = reloc
                cursor.Store(cur + total)
                moved.Store(moved.Load() + 1)
            }
        })
    }
    if old_used > 0 {
        PoisonRange(old_addr, Align8(old_used))
    } else {
        PoisonRange(old_addr, 64)
    }
    self.active_is_a = !self.active_is_a
    self.used = cursor.Load()
    self.gc_count += 1
    self.relocated += moved.Load()
    if self.VerifyLastPoison() {
        self.poison_verified += 1
    }
}

// AllocInto allocates an object on the active semispace, triggering GC on every 4th allocation,
// and stores the resulting handle into the rooted slot `into_root`.
export Nursery.AllocInto(mut self, rs: &runtime.RootScope, into_root: &runtime.Root[u64], kind: u32, payload: []u8, hash32: u32): u64 {
    self.allocs += 1
    if self.allocs % 4 == 0 {
        self.Collect(rs)
    }
    need := Align8(HdrBytes + payload.Len())
    if self.used + need > self.cap {
        self.Collect(rs)
    }
    if self.used + need > self.cap {
        raw.Fail(8, "crucible_jsvm: nursery exhausted")
    }
    from_base := self.FromAddr()
    var addr: u64 = 0
    unsafe "from_base has self.cap - self.used >= need committed writable bytes" {
        dst := raw.Offset(raw.FromAddr[u8](from_base), self.used)
        raw.Write(raw.PtrCast[u8, u32](dst), ObjMagic)
        raw.Write(raw.PtrCast[u8, u32](raw.Offset(dst, 4)), kind)
        raw.Write(raw.PtrCast[u8, u32](raw.Offset(dst, 8)), Trunc[u32](payload.Len()))
        raw.Write(raw.PtrCast[u8, u32](raw.Offset(dst, 12)), hash32)
        raw.Write(raw.PtrCast[u8, u64](raw.Offset(dst, 16)), 0)
        if payload.Len() > 0 {
            raw.Copy(raw.Offset(dst, HdrBytes), raw.Data(payload), payload.Len())
        }
        addr = u64(raw.Addr(dst))
    }
    self.used += need
    (*into_root).Set(addr)
    return addr
}

// ReadBytes copies a rooted object's payload into out_arena and verifies magic and non-poison state.
export Nursery.ReadBytes(&self, r: &runtime.Root[u64], a: &Arena): OutOfMemory!(kind: u32, hash32: u32, bytes: []u8) from a {
    addr := (*r).Get()
    if !InRange(addr, self.FromAddr(), self.used) {
        raw.Fail(8, "crucible_jsvm: handle not in active nursery semispace")
    }
    unsafe "addr is a valid live object inside active semispace[0..self.used)" {
        hp := raw.FromAddr[u8](Trunc[uint](addr))
        magic := raw.Read(raw.PtrCast[u8, u32](hp))
        if magic != ObjMagic {
            raw.Fail(8, "crucible_jsvm: read poisoned or corrupt nursery object")
        }
        kind := raw.Read(raw.PtrCast[u8, u32](raw.Offset(hp, 4)))
        len := Cast[int](raw.Read(raw.PtrCast[u8, u32](raw.Offset(hp, 8))))
        h32 := raw.Read(raw.PtrCast[u8, u32](raw.Offset(hp, 12)))
        buf := try a.Slice[u8](len)
        if len > 0 {
            raw.Copy(raw.DataMut(buf), raw.Offset(hp, HdrBytes), len)
        }
        return (kind: kind, hash32: h32, bytes: buf[..])
    }
}

export Nursery.VerifyHandle(&self, r: &runtime.Root[u64]): u64 {
    addr := (*r).Get()
    if !InRange(addr, self.FromAddr(), self.used) {
        raw.Fail(8, "crucible_jsvm: VerifyHandle outside active semispace")
    }
    unsafe "addr points to live nursery object header" {
        hp := raw.FromAddr[u8](Trunc[uint](addr))
        magic := raw.Read(raw.PtrCast[u8, u32](hp))
        if magic != ObjMagic {
            raw.Fail(8, "crucible_jsvm: VerifyHandle saw 0xDEADBEEF poison")
        }
        kind := raw.Read(raw.PtrCast[u8, u32](raw.Offset(hp, 4)))
        len := raw.Read(raw.PtrCast[u8, u32](raw.Offset(hp, 8)))
        h32 := raw.Read(raw.PtrCast[u8, u32](raw.Offset(hp, 12)))
        return (u64(kind) << 48) ^ (u64(len) << 32) ^ u64(h32)
    }
}
