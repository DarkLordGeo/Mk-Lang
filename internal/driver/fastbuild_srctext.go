// Why: the fast-build snapshot must refuse a source file edited while the build
// ran, yet the build compiled the file's normalized text (source.Normalize: no
// byte-order mark, LF line ends), not its disk bytes; comparing raw bytes with
// that text would reject every CRLF or BOM file and disable the fast path.
//
// What: fastDiskMatchesCompiled.
//
// How: a raw-bytes hash equal to the compiled text's hash settles it at once
// (an LF file without a BOM); otherwise the disk bytes, read now when the
// snapshot only had a stat hint's hash, must still hash to that hash and
// normalize to exactly the compiled text.

package driver

import (
	"os"

	"mk/internal/source"
)

// fastDiskMatchesCompiled reports whether the file at p, whose raw bytes hash
// to h in the fast-build snapshot, holds the text compiled. raw holds the bytes
// h was computed over when haveRaw is set; otherwise the file is read again,
// and bytes that no longer hash to h fail.
func fastDiskMatchesCompiled(p string, h source.Hash, raw []byte, haveRaw bool, compiled string) bool {
	if h == source.HashBytes(fastBuildFileDom, []byte(compiled)) {
		return true
	}
	if !haveRaw {
		b, err := os.ReadFile(p)
		if err != nil || source.HashBytes(fastBuildFileDom, b) != h {
			return false
		}
		raw = b
	}
	return source.Normalize(raw) == compiled
}
