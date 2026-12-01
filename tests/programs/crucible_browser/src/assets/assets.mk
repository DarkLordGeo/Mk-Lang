// Embedded JPEG, animated GIF89a, and VP8L lossless WebP assets plus RFC 7932 Brotli uncompressed metablock writer.

struct BitStream {
    buf: u64
    nbits: int
    out: List[u8]
}

BitStream.New(a: &Arena): BitStream {
    return BitStream(buf: 0, nbits: 0, out: List[u8].New(a))
}

BitStream.Push(mut self, val: u64, count: int): OutOfMemory!void {
    if count <= 0 {
        return
    }
    self.buf |= (val & ((u64(1) << Trunc[u64](count)) - 1)) << Trunc[u64](self.nbits)
    self.nbits += count
    for self.nbits >= 8 {
        try self.out.Push(Trunc[u8](self.buf & 0xFF))
        self.buf >>= 8
        self.nbits -= 8
    }
}

BitStream.Align(mut self): OutOfMemory!void {
    rem := self.nbits & 7
    if rem > 0 {
        try self.Push(0, 8 - rem)
    }
}

BitStream.PushByte(mut self, b: u8): OutOfMemory!void {
    try self.Align()
    try self.out.Push(b)
}

BitStream.Done(self): []u8 {
    BitStream(buf: _, nbits: _, out) := self
    return out.Done()[..]
}

PushU16LE(out: mut List[u8], v: int): OutOfMemory!void {
    try out.Push(Trunc[u8](v & 0xFF))
    try out.Push(Trunc[u8]((v >> 8) & 0xFF))
}

PushU32LE(out: mut List[u8], v: u32): OutOfMemory!void {
    try out.Push(Trunc[u8](v & 0xFF))
    try out.Push(Trunc[u8]((v >> 8) & 0xFF))
    try out.Push(Trunc[u8]((v >> 16) & 0xFF))
    try out.Push(Trunc[u8]((v >> 24) & 0xFF))
}

// BuildBrotliUncompressed produces a valid RFC 7932 Brotli stream using uncompressed metablocks
// split into multi-chunk blocks for streaming tests.
export BuildBrotliUncompressed(a: &Arena, data: []u8): OutOfMemory![]u8 from a {
    var bs := BitStream.New(a)
    // 1-bit WBITS=16 (0)
    try bs.Push(0, 1)
    var pos := 0
    for pos < data.Len() {
        var take := data.Len() - pos
        if take > 96 {
            take = 96
        }
        // ISLAST = 0, MNIBBLES = 0 (4 nibbles => 16 bits for MLEN - 1), MLEN - 1, ISUNCOMPRESSED = 1
        try bs.Push(0, 1)
        try bs.Push(0, 2)
        try bs.Push(Cast[u64](take - 1), 16)
        try bs.Push(1, 1)
        try bs.Align()
        for i in 0..take {
            try bs.PushByte(data[pos + i])
        }
        pos += take
    }
    // Final empty last metablock: ISLAST = 1, ISEMPTY = 1
    try bs.Push(1, 1)
    try bs.Push(1, 1)
    try bs.Align()
    return bs.Done()
}

// Minimal valid 8x8 SOF0 baseline JFIF grayscale JPEG (single quantized block DC = +3 * 16).
export const SampleJpeg: [159]u8 = [
    // SOI
    0xFF, 0xD8,
    // APP0 JFIF
    0xFF, 0xE0, 0x00, 0x10, 0x4A, 0x46, 0x49, 0x46, 0x00, 0x01, 0x01, 0x00, 0x00, 0x01, 0x00, 0x01, 0x00, 0x00,
    // DQT (tq=0, all 16)
    0xFF, 0xDB, 0x00, 0x43, 0x00,
    16, 16, 16, 16, 16, 16, 16, 16,
    16, 16, 16, 16, 16, 16, 16, 16,
    16, 16, 16, 16, 16, 16, 16, 16,
    16, 16, 16, 16, 16, 16, 16, 16,
    16, 16, 16, 16, 16, 16, 16, 16,
    16, 16, 16, 16, 16, 16, 16, 16,
    16, 16, 16, 16, 16, 16, 16, 16,
    16, 16, 16, 16, 16, 16, 16, 16,
    // SOF0 (8-bit, 8x8, 1 comp ID=1, H=1 V=1, qt=0)
    0xFF, 0xC0, 0x00, 0x0B, 0x08, 0x00, 0x08, 0x00, 0x08, 0x01, 0x01, 0x11, 0x00,
    // DHT DC 0: 1-bit code `0` -> sym 2
    0xFF, 0xC4, 0x00, 0x14, 0x00,
    1, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0,
    0x02,
    // DHT AC 0: 1-bit code `0` -> sym 0 (EOB)
    0xFF, 0xC4, 0x00, 0x14, 0x10,
    1, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0,
    0x00,
    // SOS (1 comp, td=0 ta=0, Ss=0 Se=63 AhAl=0)
    0xFF, 0xDA, 0x00, 0x08, 0x01, 0x01, 0x00, 0x00, 0x3F, 0x00,
    // Entropy data: `0` (DC sym 2) + `11` (+3) + `0` (EOB) + `1111` pad = 0x6F
    0x6F,
    // EOI
    0xFF, 0xD9,
]

// Valid 2x2 GIF89a 2-frame animated image.
export const SampleGif: [68]u8 = [
    // GIF89a header + 2x2 LSD (GCT flag=1, 2 colors)
    0x47, 0x49, 0x46, 0x38, 0x39, 0x61, 0x02, 0x00, 0x02, 0x00, 0x80, 0x00, 0x00,
    // Global Color Table: 2 RGB entries
    0x12, 0x34, 0x56, 0xE1, 0x48, 0x92,
    // Frame 1 GCE (50ms, disposal 1)
    0x21, 0xF9, 0x04, 0x04, 0x05, 0x00, 0x00, 0x00,
    // Frame 1 Image Descriptor + LZW [4, 0, 1, 4, 1, 0, 5]
    0x2C, 0x00, 0x00, 0x00, 0x00, 0x02, 0x00, 0x02, 0x00, 0x00,
    0x02, 0x03, 0x44, 0x18, 0x14, 0x00,
    // Frame 2 GCE (80ms, disposal 0)
    0x21, 0xF9, 0x04, 0x00, 0x08, 0x00, 0x00, 0x00,
    // Frame 2 Image Descriptor + LZW [4, 1, 1, 4, 0, 1, 5]
    0x2C, 0x00, 0x00, 0x00, 0x00, 0x02, 0x00, 0x02, 0x00, 0x00,
    0x02, 0x03, 0x4C, 0x88, 0x14, 0x00,
    // Trailer
    0x3B,
]

// BuildSampleWebp builds a valid 2x2 VP8L lossless RGBA WebP asset in RIFF framing.
export BuildSampleWebp(a: &Arena): OutOfMemory![]u8 from a {
    var vp8l := List[u8].New(a)
    // VP8L signature 0x2F
    try vp8l.Push(0x2F)
    // w-1=1 (14b) | (h-1=1 << 14) | (alpha=1 << 28) | (ver=0 << 29)
    try PushU32LE(mut vp8l, 0x10004001)
    var bs := BitStream.New(a)
    // transform=0, color_cache=0, meta_prefix=0
    try bs.Push(0, 1)
    try bs.Push(0, 1)
    try bs.Push(0, 1)
    // Green tree: simple (1), 2 syms (1), is_first_8 (1), sym0=0x55 (8b), sym1=0xAA (8b)
    try bs.Push(1, 1)
    try bs.Push(1, 1)
    try bs.Push(1, 1)
    try bs.Push(0x55, 8)
    try bs.Push(0xAA, 8)
    // Red tree: simple (1), 1 sym (0), is_first_8 (1), sym0=0x7E
    try bs.Push(1, 1)
    try bs.Push(0, 1)
    try bs.Push(1, 1)
    try bs.Push(0x7E, 8)
    // Blue tree: simple (1), 1 sym (0), is_first_8 (1), sym0=0x3C
    try bs.Push(1, 1)
    try bs.Push(0, 1)
    try bs.Push(1, 1)
    try bs.Push(0x3C, 8)
    // Alpha tree: simple (1), 1 sym (0), is_first_8 (1), sym0=0xFF
    try bs.Push(1, 1)
    try bs.Push(0, 1)
    try bs.Push(1, 1)
    try bs.Push(0xFF, 8)
    // Dist tree: simple (1), 1 sym (0), is_first_8 (0), sym0=0 (1b)
    try bs.Push(1, 1)
    try bs.Push(0, 1)
    try bs.Push(0, 1)
    try bs.Push(0, 1)
    // 4 pixels (2x2) selecting Green sym0, sym1, sym1, sym0
    try bs.Push(0, 1)
    try bs.Push(1, 1)
    try bs.Push(1, 1)
    try bs.Push(0, 1)
    try bs.Align()
    payload := bs.Done()
    for b in payload {
        try vp8l.Push(b)
    }
    chunk := vp8l.Done()

    var riff := List[u8].New(a)
    try riff.Push(0x52) // 'R'
    try riff.Push(0x49) // 'I'
    try riff.Push(0x46) // 'F'
    try riff.Push(0x46) // 'F'
    pad := if (chunk.Len() & 1) == 1 { 1 } else { 0 }
    try PushU32LE(mut riff, Cast[u32](4 + 8 + chunk.Len() + pad))
    try riff.Push(0x57) // 'W'
    try riff.Push(0x45) // 'E'
    try riff.Push(0x42) // 'B'
    try riff.Push(0x50) // 'P'
    try riff.Push(0x56) // 'V'
    try riff.Push(0x50) // 'P'
    try riff.Push(0x38) // '8'
    try riff.Push(0x4C) // 'L'
    try PushU32LE(mut riff, Cast[u32](chunk.Len()))
    for b in chunk {
        try riff.Push(b)
    }
    if pad == 1 {
        try riff.Push(0)
    }
    _ = PushU16LE
    return riff.Done()[..]
}
