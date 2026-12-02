// Why: hex of large inputs is limited by one table load per byte; vector
// shuffles do 16 bytes a step at the hosted baseline.
//
// What: HexEncodeVec and HexDecodeVec, the vector paths of hex.mk.
//
// How: the method of Muła's "SIMD-ized hex encoding and decoding" and of
// Lemire's hex decoder. Encoding splits each byte into its two nibbles,
// maps both through one 16-entry table (Lookup16, pshufb) and interleaves
// them; decoding classifies 32 characters as digits or letters of either
// case by two wrapping subtractions, refuses the block if any lane is
// neither, and packs each pair of nibbles into a byte. A decode step that
// meets a byte that is not a hex digit stops, and the scalar loop goes on
// from that step and names the byte, so errors are the scalar path's.

import std.simd.kernel

// HexEncodeVec delegates to std.simd.kernel.HexEncodeKernel (AVX-512BW / AVX2 /
// 128-bit SIMD).
HexEncodeVec(dst: mut []u8, data: []u8): int {
    return kernel.HexEncodeKernel(dst, data)
}

// HexDecodeVec delegates to std.simd.kernel.HexDecodeKernel (AVX-512BW / AVX2 /
// 128-bit SIMD).
HexDecodeVec(dst: mut []u8, b: []u8): int {
    return kernel.HexDecodeKernel(dst, b)
}
