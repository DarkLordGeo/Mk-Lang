// Why: decode GIF87a and GIF89a single-frame and animated images with LZW
// decompression, interlacing, transparency, disposal modes, and strict frame
// and dimension bounds in pure safe Mk.
//
// What: GifFrame, GifAnimation, DecodeGifAnimation, and DecodeGif (first frame).
//
// How: streams sub-blocks directly into an LSB-first variable-bit LZW decoder,
// compositing each frame onto an RGBA8 canvas respecting disposal methods 0..3;
// frame snapshots are counted against limits.max_bytes, scratch is freed.

import std.image

/// GifFrame stores one composited RGBA8 frame and its display delay in milliseconds.
export view struct GifFrame {
    export image: image.Image
    export delay_ms: int
}

/// GifAnimation holds all composited frames, screen size, and repeat count (0 = infinite).
export view struct GifAnimation {
    export width: int
    export height: int
    export loop_count: int
    export frames: []GifFrame
}

struct GifGce {
    disposal: int
    has_transp: bool
    transp_idx: u8
    delay_ms: int
}

DefaultGce(): GifGce {
    return GifGce(disposal: 0, has_transp: false, transp_idx: 0, delay_ms: 0)
}

/// DecodeGifAnimation decodes all frames of an animated GIF87a/89a stream under
/// limits: each frame is a full RGBA8 canvas, and the frames together take at
/// most limits.max_bytes (when positive). Working buffers (two canvases and one
/// frame's indices) live in a scratch arena freed before return.
export DecodeGifAnimation(a: &Arena, data: []u8, limits: Limits): image.Error!GifAnimation from a {
    return try DecodeGifFrames(a, data, limits, false)
}

/// DecodeGif decodes the first composited RGBA8 frame of a GIF image under
/// limits; it stops after that frame and does not read the rest of the stream.
export DecodeGif(a: &Arena, data: []u8, limits: Limits): image.Error!image.Image from a {
    anim := try DecodeGifFrames(a, data, limits, true)
    return anim.frames[0].image
}

// DecodeGifFrames decodes frames up to the trailer, or only the first one
// when first_only.
DecodeGifFrames(a: &Arena, data: []u8, limits: Limits, first_only: bool): image.Error!GifAnimation from a {
    if data.Len() < 13 || (!MatchesMagic(data, "GIF87a") && !MatchesMagic(data, "GIF89a")) {
        fail image.Invalid(why: image.Why.BadSignature)
    }
    w := try ReadU16LE(data, 6)
    h := try ReadU16LE(data, 8)
    canvas_bytes := try CheckImageDims(w, h, 4, limits)

    packed := data[10]
    has_gct := (packed & 0x80) != 0
    gct_count := if has_gct { 1 << Cast[int]((packed & 0x07) + 1) } else { 0 }

    var pos := 13
    var gct: []u8 = data[0..0]
    if has_gct {
        need := gct_count * 3
        if pos + need > data.Len() {
            fail image.Invalid(why: image.Why.Truncated)
        }
        gct = data[pos..pos + need]
        pos += need
    }

    max_out_frames := if limits.max_bytes > 0 { limits.max_bytes / canvas_bytes } else { 0 }
    var work := try a.Sub()
    defer work.Free()
    canvas := try work.Slice[u8](canvas_bytes)
    prev_canvas := try work.Slice[u8](canvas_bytes)
    var frames := List[GifFrame].New(a)
    var gce := DefaultGce()
    var loop_count := 1

    for pos < data.Len() {
        blk := data[pos]
        pos += 1
        if blk == 0x3B {
            break
        }
        if blk == 0x21 {
            if pos >= data.Len() {
                fail image.Invalid(why: image.Why.Truncated)
            }
            label := data[pos]
            pos += 1
            if label == 0xF9 {
                if pos >= data.Len() || data[pos] != 4 || pos + 6 > data.Len() {
                    fail image.Invalid(why: image.Why.BadChunk)
                }
                g_packed := data[pos + 1]
                delay_cs := try ReadU16LE(data, pos + 2)
                gce = GifGce(
                    disposal: Cast[int]((g_packed >> 2) & 0x07),
                    has_transp: (g_packed & 0x01) != 0,
                    transp_idx: data[pos + 4],
                    delay_ms: delay_cs * 10,
                )
                pos += 6
                continue
            }
            if label == 0xFF {
                app_res := try ParseGifAppExt(data, pos)
                pos = app_res.next
                if app_res.has_loop {
                    loop_count = app_res.loop_count
                }
                continue
            }
            pos = try SkipGifSubBlocks(data, pos)
            continue
        }
        if blk != 0x2C {
            fail image.Invalid(why: image.Why.BadChunk)
        }
        max_f := if limits.max_frames > 0 { limits.max_frames } else { DefaultMaxFrames }
        if frames.Len() >= max_f || (max_out_frames > 0 && frames.Len() >= max_out_frames) {
            fail image.TooLarge
        }

        if pos + 9 > data.Len() {
            fail image.Invalid(why: image.Why.Truncated)
        }
        left := try ReadU16LE(data, pos)
        top := try ReadU16LE(data, pos + 2)
        iw := try ReadU16LE(data, pos + 4)
        ih := try ReadU16LE(data, pos + 6)
        ipacked := data[pos + 8]
        pos += 9

        _ = try CheckImageDims(iw, ih, 1, limits)
        has_lct := (ipacked & 0x80) != 0
        interlaced := (ipacked & 0x40) != 0
        var palette := gct
        if has_lct {
            lct_count := 1 << Cast[int]((ipacked & 0x07) + 1)
            need := lct_count * 3
            if pos + need > data.Len() {
                fail image.Invalid(why: image.Why.Truncated)
            }
            palette = data[pos..pos + need]
            pos += need
        }
        if palette.Len() < 3 {
            fail image.Invalid(why: image.Why.BadHeader)
        }
        if pos >= data.Len() {
            fail image.Invalid(why: image.Why.Truncated)
        }
        min_code := Cast[int](data[pos])
        pos += 1
        if min_code < 2 || min_code > 8 {
            fail image.Invalid(why: image.Why.BadImage)
        }

        if gce.disposal == 3 {
            prev_canvas.CopyFrom(canvas[..])
        }
        rect := GifRect(left: left, top: top, iw: iw, ih: ih, cw: w, ch: h)
        pos = try DrawGifFrame(&work, data, pos, min_code, interlaced, canvas, palette, rect, gce)

        snap := try a.Slice[u8](canvas_bytes)
        snap.CopyFrom(canvas[..])
        try frames.Push(GifFrame(
            image: image.Image(width: w, height: h, pixels: image.Pixels.Rgba8, data: snap[..]),
            delay_ms: gce.delay_ms,
        ))

        if gce.disposal == 2 {
            ClearGifRect(canvas, left, top, iw, ih, w, h)
        } else if gce.disposal == 3 {
            RestoreGifRect(canvas, prev_canvas[..], left, top, iw, ih, w, h)
        }
        gce = DefaultGce()
        if first_only {
            break
        }
    }

    if frames.Len() == 0 {
        fail image.Invalid(why: image.Why.BadImage)
    }
    return GifAnimation(
        width: w,
        height: h,
        loop_count: loop_count,
        frames: frames.Done()[..],
    )
}

struct GifRect {
    left: int
    top: int
    iw: int
    ih: int
    cw: int
    ch: int
}

// DrawGifFrame decodes one frame's LZW indices starting at pos into a
// scratch arena of its own, deinterlaces them, and composites them onto
// canvas. It returns the position after the frame's data.
DrawGifFrame(
    parent: &Arena,
    data: []u8,
    pos: int,
    min_code: int,
    interlaced: bool,
    canvas: mut []u8,
    palette: []u8,
    r: GifRect,
    gce: GifGce,
): image.Error!int {
    var tmp := try parent.Sub()
    defer tmp.Free()
    indices := try tmp.Slice[u8](r.iw * r.ih)
    next := try DecodeGifLzw(data, pos, min_code, indices)
    if interlaced {
        try DeinterlaceGif(&tmp, indices, r.iw, r.ih)
    }
    CompositeGifFrame(canvas, palette, indices[..], r.left, r.top, r.iw, r.ih, r.cw, r.ch, gce)
    return next
}

ParseGifAppExt(data: []u8, pos0: int): image.Error!(next: int, has_loop: bool, loop_count: int) {
    if pos0 >= data.Len() {
        fail image.Invalid(why: image.Why.Truncated)
    }
    sz := Cast[int](data[pos0])
    var pos := pos0 + 1
    if pos + sz > data.Len() {
        fail image.Invalid(why: image.Why.Truncated)
    }
    is_netscape := sz == 11 && MatchesMagic(data[pos..pos + 11], "NETSCAPE2.0")
    pos += sz
    var has_loop := false
    var loops := 1
    for {
        if pos >= data.Len() {
            fail image.Invalid(why: image.Why.Truncated)
        }
        bsz := Cast[int](data[pos])
        pos += 1
        if bsz == 0 {
            break
        }
        if pos + bsz > data.Len() {
            fail image.Invalid(why: image.Why.Truncated)
        }
        if is_netscape && bsz >= 3 && data[pos] == 1 {
            loops = try ReadU16LE(data, pos + 1)
            has_loop = true
        }
        pos += bsz
    }
    return (next: pos, has_loop: has_loop, loop_count: loops)
}

SkipGifSubBlocks(data: []u8, pos0: int): image.Error!int {
    var pos := pos0
    for {
        if pos >= data.Len() {
            fail image.Invalid(why: image.Why.Truncated)
        }
        sz := Cast[int](data[pos])
        pos += 1
        if sz == 0 {
            return pos
        }
        if pos + sz > data.Len() {
            fail image.Invalid(why: image.Why.Truncated)
        }
        pos += sz
    }
}

view struct GifSubBits {
    data: []u8
    pos: int
    block_rem: int
    buf: u32
    nbits: int
    ended: bool
}

GifSubBits.ReadCode(mut self, width: int): image.Error!int {
    for self.nbits < width {
        if self.block_rem == 0 {
            if self.ended || self.pos >= self.data.Len() {
                fail image.Invalid(why: image.Why.Truncated)
            }
            sz := Cast[int](self.data[self.pos])
            self.pos += 1
            if sz == 0 {
                self.ended = true
                fail image.Invalid(why: image.Why.Truncated)
            }
            if self.pos + sz > self.data.Len() {
                fail image.Invalid(why: image.Why.Truncated)
            }
            self.block_rem = sz
        }
        b := u32(self.data[self.pos])
        self.pos += 1
        self.block_rem -= 1
        self.buf |= b << Trunc[u32](self.nbits)
        self.nbits += 8
    }
    mask := (u32(1) << Trunc[u32](width)) - 1
    out := Cast[int](self.buf & mask)
    self.buf >>= Trunc[u32](width)
    self.nbits -= width
    return out
}

DecodeGifLzw(data: []u8, pos0: int, min_bits: int, out: mut []u8): image.Error!int {
    var bits := GifSubBits(data: data, pos: pos0, block_rem: 0, buf: 0, nbits: 0, ended: false)
    clear_code := 1 << min_bits
    eoi_code := clear_code + 1

    var prefix: [4096]i16 = [-1; 4096]
    var suffix: [4096]u8 = [0; 4096]
    var stack: [4096]u8 = [0; 4096]

    var code_size := min_bits + 1
    var next_code := eoi_code + 1
    var code_limit := 1 << code_size
    var old_code := -1
    var first_char: u8 = 0
    var out_idx := 0

    for {
        code := try bits.ReadCode(code_size)
        if code == clear_code {
            code_size = min_bits + 1
            next_code = eoi_code + 1
            code_limit = 1 << code_size
            old_code = -1
            continue
        }
        if code == eoi_code {
            break
        }
        if out_idx >= out.Len() {
            // Stop cleanly on excess codes once pixel buffer is completely filled.
            break
        }
        var sp := 0
        var c := code
        if c == next_code {
            if old_code < 0 {
                fail image.Invalid(why: image.Why.BadImage)
            }
            stack[sp] = first_char
            sp += 1
            c = old_code
        } else if c > next_code {
            fail image.Invalid(why: image.Why.BadImage)
        }
        for c >= clear_code {
            if sp >= 4096 || c >= 4096 {
                fail image.Invalid(why: image.Why.BadImage)
            }
            stack[sp] = suffix[c]
            sp += 1
            c = Cast[int](prefix[c])
            if c < 0 {
                fail image.Invalid(why: image.Why.BadImage)
            }
        }
        first_char = Trunc[u8](c)
        stack[sp] = first_char
        sp += 1

        for sp > 0 && out_idx < out.Len() {
            sp -= 1
            out[out_idx] = stack[sp]
            out_idx += 1
        }
        if old_code >= 0 && next_code < 4096 {
            prefix[next_code] = Trunc[i16](old_code)
            suffix[next_code] = first_char
            next_code += 1
            if next_code == code_limit && code_size < 12 {
                code_size += 1
                code_limit = 1 << code_size
            }
        }
        old_code = code
    }

    // Consume remaining zero-terminator sub-blocks cleanly.
    var end_pos := bits.pos + bits.block_rem
    if !bits.ended {
        end_pos = try SkipGifSubBlocks(data, end_pos)
    }
    return end_pos
}

DeinterlaceGif(a: &Arena, buf: mut []u8, w: int, h: int): image.Error!void {
    copy := try a.Slice[u8](buf.Len())
    copy.CopyFrom(buf[..])
    starts: [4]int = [0, 4, 2, 1]
    steps: [4]int = [8, 8, 4, 2]
    var src_row := 0
    for p in 0..4 {
        var y := starts[p]
        for y < h && src_row < h {
            dst_off := y * w
            src_off := src_row * w
            for x in 0..w {
                buf[dst_off + x] = copy[src_off + x]
            }
            y += steps[p]
            src_row += 1
        }
    }
}

CompositeGifFrame(
    canvas: mut []u8,
    palette: []u8,
    indices: []u8,
    left: int,
    top: int,
    iw: int,
    ih: int,
    cw: int,
    ch: int,
    gce: GifGce,
) {
    max_col := palette.Len() / 3
    for iy in 0..ih {
        cy := top + iy
        if cy < 0 || cy >= ch {
            continue
        }
        for ix in 0..iw {
            cx := left + ix
            if cx < 0 || cx >= cw {
                continue
            }
            pidx := indices[iy * iw + ix]
            if gce.has_transp && pidx == gce.transp_idx {
                continue
            }
            if Cast[int](pidx) >= max_col {
                continue
            }
            pal_off := Cast[int](pidx) * 3
            dst := (cy * cw + cx) * 4
            canvas[dst] = palette[pal_off]
            canvas[dst + 1] = palette[pal_off + 1]
            canvas[dst + 2] = palette[pal_off + 2]
            canvas[dst + 3] = 255
        }
    }
}

ClearGifRect(canvas: mut []u8, left: int, top: int, iw: int, ih: int, cw: int, ch: int) {
    for iy in 0..ih {
        cy := top + iy
        if cy < 0 || cy >= ch {
            continue
        }
        for ix in 0..iw {
            cx := left + ix
            if cx < 0 || cx >= cw {
                continue
            }
            dst := (cy * cw + cx) * 4
            canvas[dst] = 0
            canvas[dst + 1] = 0
            canvas[dst + 2] = 0
            canvas[dst + 3] = 0
        }
    }
}

RestoreGifRect(canvas: mut []u8, prev: []u8, left: int, top: int, iw: int, ih: int, cw: int, ch: int) {
    for iy in 0..ih {
        cy := top + iy
        if cy < 0 || cy >= ch {
            continue
        }
        for ix in 0..iw {
            cx := left + ix
            if cx < 0 || cx >= cw {
                continue
            }
            dst := (cy * cw + cx) * 4
            canvas[dst] = prev[dst]
            canvas[dst + 1] = prev[dst + 1]
            canvas[dst + 2] = prev[dst + 2]
            canvas[dst + 3] = prev[dst + 3]
        }
    }
}
