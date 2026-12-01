// Multi-carrier scene compositor:
// Receives Box[TileDesc] over Chan (exercising xthread_free across carriers),
// yields cooperatively (runtime.YieldIfNeeded), manages scene nodes in HeapPool + SmallList,
// inspects layers via gen dyn.OfShared(Drawable), sorts via Slice.Sort, and verifies VolatileSlice tiles.

import std.coll
import std.dyn
import std.mem
import std.runtime
import src.model
import src.shm
import src.worker

export interface Drawable {
    DrawTag(&self): u64
    PaintHash(&self, bias: u64): u64
}

gen dyn.OfShared(Drawable)

export struct LayerSprite {
    export asset_id: int
    export z_order: int
    export kind_code: u64
    export pixel_hash: u64
}

impl Drawable for LayerSprite {
    DrawTag(&self): u64 {
        return (self.kind_code << 32) ^ Cast[u64](self.asset_id)
    }

    PaintHash(&self, bias: u64): u64 {
        return model.FnvMix64(self.pixel_hash ^ bias, Cast[u64](self.z_order))
    }
}

struct SceneNode {
    sprite: LayerSprite
    slot: int
    width: int
    height: int
    frames: int
}

struct SortKey {
    z_order: int
    asset_id: int
    slot: int
    paint_hash: u64
}

ConsumeTask(
    h: &Heap,
    io: Io,
    tile_shm: &shm.TileShm,
    ch: &Chan[Box[worker.TileDesc]],
    mu: &Mutex[u64],
    count: int,
    out_list: &Mutex[int],
    pool_hash: &Mutex[u64],
    done_tiles: mut []LayerSprite,
    slot_base: int,
) {
    var a := Arena.New(h).Must()
    defer a.Free()

    for i in 0..count {
        _ = runtime.YieldIfNeeded(io) else {}
        box := ch.Recv(io) else {
            Panic("crucible_browser: compositor Recv failed")
        }
        // Take/free Box on whichever carrier resumed this compositor task -> xthread_free.
        desc := box.Take(h.Alloc())
        tile := tile_shm.ReadSealedTile(&a, desc.slot).Must()
        if tile.width != desc.width || tile.height != desc.height || tile.pixels.Len() != desc.pixel_len {
            Panic("crucible_browser: VolatileSlice tile metadata mismatch")
        }
        ph := model.FnvBytes(0xCBF2_9CE4_8422_2325, tile.pixels)
        sp := LayerSprite(asset_id: desc.asset_id, z_order: desc.z_order, kind_code: desc.kind_code, pixel_hash: ph)
        done_tiles[slot_base + i] = sp
        var g := mu.Lock(io).Must()
        *g.Mut() = model.FnvMix64(*g.Ref(), ph ^ Cast[u64](desc.frames))
        g.Unlock()
        _ = out_list
        _ = pool_hash
    }
}

export RunCompositor(h: &Heap, io: Io, tile_shm: &shm.TileShm, ch: &Chan[Box[worker.TileDesc]], expected_tiles: int): u64 {
    var a := Arena.New(h).Must()
    defer a.Free()

    var dummy := LayerSprite(asset_id: 0, z_order: 0, kind_code: 0, pixel_hash: 0)
    half := expected_tiles / 2
    var part0 := a.Slice[LayerSprite](half).Must()
    var part1 := a.Slice[LayerSprite](expected_tiles - half).Must()
    for i in 0..half {
        part0[i] = dummy
    }
    for i in 0..expected_tiles - half {
        part1[i] = dummy
    }

    var mix_mu := Mutex[u64].New(0x9E37_79B9_7F4A_7C15)
    var aux_a := Mutex[int].New(0)
    var aux_b := Mutex[u64].New(0)

    // Two concurrent compositor tasks draining tiles and freeing worker Boxes across carriers.
    scope cs := io.Scope() {
        cs.go ConsumeTask(h, io, tile_shm, ch, &mix_mu, half, &aux_a, &aux_b, mut part0[..], 0)
        cs.go ConsumeTask(h, io, tile_shm, ch, &mix_mu, expected_tiles - half, &aux_a, &aux_b, mut part1[..], 0)
    }

    // Build HeapPool[SceneNode] exercising Handle[T], Get, GetMut, GetPair, IterMut, Replace, Take, Free.
    var pool := mem.HeapPool[SceneNode].New(h.Alloc())
    defer pool.Free(h.Alloc())

    var handles := coll.SmallList[mem.Handle[SceneNode], 4].New(&a)
    for i in 0..half {
        sp := part0[i]
        nd := SceneNode(sprite: sp, slot: i, width: 2, height: 2, frames: 1)
        hdl := pool.Add(h.Alloc(), nd).Must()
        handles.Push(hdl).Must()
    }
    for i in 0..expected_tiles - half {
        sp := part1[i]
        nd := SceneNode(sprite: sp, slot: half + i, width: 2, height: 2, frames: 1)
        hdl := pool.Add(h.Alloc(), nd).Must()
        handles.Push(hdl).Must()
    }
    if !handles.IsSpilled() {
        Panic("crucible_browser: expected SmallList[Handle, 4] to spill past inline capacity")
    }

    // Exercise GetMut, GetPair, Replace, Take + stale handle check.
    h0 := handles.AsSlice()[0]
    h1 := handles.AsSlice()[1]
    if p := pool.GetPair(h0, h1) {
        p.a.frames += 1
        p.b.frames += 2
    } else {
        Panic("crucible_browser: HeapPool.GetPair failed")
    }
    var transient_h := pool.Add(h.Alloc(), SceneNode(sprite: dummy, slot: 99, width: 1, height: 1, frames: 1)).Must()
    replaced := pool.Replace(transient_h, SceneNode(sprite: dummy, slot: 88, width: 1, height: 1, frames: 3))
    if !replaced.ok {
        Panic("crucible_browser: HeapPool.Replace failed")
    }
    taken := pool.Take(transient_h)
    if taken.IsNone() || pool.Get(transient_h).IsSome() {
        Panic("crucible_browser: HeapPool.Take did not invalidate stale handle")
    }

    // Mutate pool entries via IterMut.
    for entry in pool.IterMut() {
        entry.value.sprite.z_order += 1
    }

    // Build SmallList[SortKey, 4], exercise dyn.OfShared, and sort deterministically via Slice.Sort.
    var sort_list := coll.SmallList[SortKey, 4].New(&a)
    for hdl in handles.AsSlice() {
        nd := pool.Get(hdl).Must()
        d := DrawableDynShared.Of(&nd.sprite)
        ph := d.PaintHash(d.DrawTag())
        sort_list.Push(SortKey(z_order: nd.sprite.z_order, asset_id: nd.sprite.asset_id, slot: nd.slot, paint_hash: ph)).Must()
    }
    if !sort_list.IsSpilled() {
        Panic("crucible_browser: expected SmallList[SortKey, 4] to spill")
    }
    sort_list.AsMutSlice().Sort(fn(lhs: &SortKey, rhs: &SortKey): bool {
        if lhs.z_order != rhs.z_order {
            return lhs.z_order < rhs.z_order
        }
        if lhs.asset_id != rhs.asset_id {
            return lhs.asset_id < rhs.asset_id
        }
        return lhs.paint_hash < rhs.paint_hash
    })

    var final_cs: u64 = 0x517CC1B7_27220A95
    for k in sort_list.IterMut() {
        final_cs = model.FnvMix64(final_cs, Cast[u64](k.z_order))
        final_cs = model.FnvMix64(final_cs, Cast[u64](k.asset_id))
        final_cs = model.FnvMix64(final_cs, k.paint_hash)
    }
    return final_cs
}
