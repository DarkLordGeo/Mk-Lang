// Why: base64 of large inputs is limited by the scalar loop's one table
// load per character; byte shuffles do 16 characters at once.
//
// What: Base64EncodeVec and Base64DecodeVec, the vector paths of base64.mk,
// with the compile-time tables EncShift, DecLo, DecHi and DecRoll for the
// standard and URL alphabets.
//
// How: Muła and Lemire's method ("Faster Base64 Encoding and Decoding Using
// AVX2 Instructions", ACM TOMS 44(3), 2018) in its 16-byte SSSE3 form,
// where std.simd's Lookup16 is pshufb. Encoding takes 12 bytes to 16
// characters a step: a shuffle spreads each three bytes over a 32-bit lane,
// two multiplies on 16-bit lanes move the four 6-bit fields to the four
// bytes, and one lookup on a reduced index adds each field's offset to its
// character. Decoding takes 16 characters to 12 bytes: two lookups by
// nibble classify each byte (a byte is in the alphabet exactly when its two
// class sets share no bit), one lookup by high nibble gives the offset from
// character to value, and shifts pack four 6-bit values into three bytes.
// A decode step that meets a byte outside the alphabet stops, and the
// scalar loop goes on from there and names the byte, so errors and their
// offsets are the scalar path's.

import std.simd.kernel

// Base64EncodeVec delegates to std.simd.kernel.Base64EncodeKernel (AVX-512BW /
// AVX2 / 128-bit SIMD).
Base64EncodeVec(dst: mut []u8, data: []u8, url: bool): (read: int, wrote: int) {
    return kernel.Base64EncodeKernel(dst, data, url)
}

// Base64DecodeVec delegates to std.simd.kernel.Base64DecodeKernel (AVX-512BW /
// AVX2 / 128-bit SIMD).
Base64DecodeVec(dst: mut []u8, b: []u8, url: bool): (read: int, wrote: int) {
    return kernel.Base64DecodeKernel(dst, b, url)
}
