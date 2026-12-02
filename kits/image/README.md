# `kits/image`

Memory-safe, zero-`unsafe`, bounded image decoders for Mk built on `std.image`.

## Depend on it

From a toolchain with `kits/` or `MK_KITS`, add `image` offline:

```sh
mk install --kit image
```

That adds `pkg.Dep(name: "image", kit: "image")` to `pkg.mk`. Then `import image`.

## Supported Formats
- **JPEG** (`DecodeJpeg`): Baseline (`SOF0`) and Progressive (`SOF2`) with Huffman coding, 8/16-bit quantization tables, restart intervals (`DRI`/`RST`), integer IDCT, chroma upsampling (4:4:4, 4:2:2, 4:4:0, 4:2:0), Gray8 / YCbCr->RGB / CMYK->RGB.
- **GIF** (`DecodeGif`, `DecodeGifAnimation`): GIF87a and GIF89a with LZW decompression, local/global color tables, transparency, interlacing, and frame disposal methods (`0..3`) with bounded frame count.
- **WebP** (`DecodeWebp`): RIFF container (`VP8 `, `VP8L`, `VP8X`, `ALPH`), full `VP8L` lossless (all 4 transforms, color cache, canonical prefix & meta codes, 2D LZ77 distances) and `VP8` lossy keyframe (boolean arithmetic coder, intra 4x4/16x16/8x8 prediction, WHT + IDCT, BT.601 YUV->RGB).
- **Auto-detect** (`Decode`): Sniffs JPEG, GIF, WebP (and delegates PNG to `std.image.DecodePng` under the same limits, through `PngLimitsOf`).

## Limits

`Limits.max_bytes` (when positive) bounds every decoded image and is checked before allocating. `DecodeGifAnimation` counts all frames together against it (each frame is a full RGBA8 canvas); `DecodeGif` decodes only the first frame. VP8L prefix-code groups after the first count against it too, and VP8L code lengths must form a complete prefix code. Scratch buffers are freed before a decoder returns.
