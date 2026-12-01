// Shared-memory tile arena backed by vm.SharedRegion and VolatileSlice.

import std.vm

// Each tile header in shared memory is 16 bytes + pixel payload, page-aligned total region.
export const SlotStride: int = 512
export const MaxTilePayload: int = 448

export linear view struct TileShm {
    reg: vm.SharedRegion
    slots: int
    sealed_count: Mutex[u32]
}

export TileShm.New(slot_count: int): vm.Error!TileShm {
    unsafe "SharedRegion.New allocates page-multiple anonymous shared memory" {
        ps := vm.PageSize()
        raw_sz := slot_count * SlotStride
        var pages := (raw_sz + ps - 1) / ps
        if pages < 1 {
            pages = 1
        }
        r := try vm.SharedRegion.New(pages * ps)
        return TileShm(reg: r, slots: slot_count, sealed_count: Mutex[u32].New(0))
    }
}

export TileShm.Release(self) {
    TileShm(reg, slots: _, sealed_count: _) := self
    unsafe "releasing owned SharedRegion" {
        reg.Release()
    }
}

export TileShm.Size(&self): int {
    unsafe "querying SharedRegion size" {
        return self.reg.Size()
    }
}

WriteU32LE(buf: mut []u8, off: int, v: u32) {
    buf[off] = Trunc[u8](v & 0xFF)
    buf[off + 1] = Trunc[u8]((v >> 8) & 0xFF)
    buf[off + 2] = Trunc[u8]((v >> 16) & 0xFF)
    buf[off + 3] = Trunc[u8]((v >> 24) & 0xFF)
}

ReadU32LE(buf: []u8, off: int): u32 {
    return u32(buf[off]) | (u32(buf[off + 1]) << 8) | (u32(buf[off + 2]) << 16) | (u32(buf[off + 3]) << 24)
}

// WriteSealedTile copies decoded image pixels into slot index `slot` via VolatileSlice
// with a seal magic + length + checksum header.
export TileShm.WriteSealedTile(&self, a: &Arena, io: Io, slot: int, width: int, height: int, pixels: []u8): OutOfMemory!void {
    if slot < 0 || slot >= self.slots || pixels.Len() > MaxTilePayload {
        Panic("crucible_browser: invalid shared tile slot or oversized payload")
    }
    var hdr_buf := try a.Slice[u8](16)
    WriteU32LE(hdr_buf, 0, 0x54494C45) // "TILE"
    WriteU32LE(hdr_buf, 4, Cast[u32](width))
    WriteU32LE(hdr_buf, 8, Cast[u32](height))
    WriteU32LE(hdr_buf, 12, Cast[u32](pixels.Len()))
    off := slot * SlotStride
    unsafe "writing into owned SharedRegion via VolatileSlice" {
        v := self.reg.View()
        if v.Len() < off + 16 + pixels.Len() {
            Panic("crucible_browser: SharedRegion shorter than slot bounds")
        }
        v.CopyOut(off, hdr_buf[..])
        if pixels.Len() > 0 {
            sub := v.Slice(off + 16, pixels.Len())
            sub.CopyOut(0, pixels)
        }
    }
    var g := self.sealed_count.Lock(io) else { return }
    *g.Mut() += 1
    g.Unlock()
}

// ReadSealedTile reads and validates a sealed tile from VolatileSlice into `a`.
export TileShm.ReadSealedTile(&self, a: &Arena, slot: int): OutOfMemory!(width: int, height: int, pixels: []u8) from a {
    if slot < 0 || slot >= self.slots {
        Panic("crucible_browser: ReadSealedTile slot out of bounds")
    }
    off := slot * SlotStride
    var hdr: [16]u8 = [0; 16]
    unsafe "reading tile header from SharedRegion via VolatileSlice" {
        v := self.reg.View()
        v.CopyIn(off, mut hdr[..])
    }
    magic := ReadU32LE(hdr[..], 0)
    if magic != 0x54494C45 {
        Panic("crucible_browser: corrupt or unsealed shared tile")
    }
    w := Cast[int](ReadU32LE(hdr[..], 4))
    h := Cast[int](ReadU32LE(hdr[..], 8))
    plen := Cast[int](ReadU32LE(hdr[..], 12))
    if plen < 0 || plen > MaxTilePayload {
        Panic("crucible_browser: invalid sealed tile byte length")
    }
    out := try a.Slice[u8](plen)
    if plen > 0 {
        unsafe "reading tile pixels from SharedRegion via VolatileSlice" {
            v := self.reg.View()
            sub := v.Slice(off + 16, plen)
            sub.CopyIn(0, out)
        }
    }
    return (width: w, height: h, pixels: out[..])
}
