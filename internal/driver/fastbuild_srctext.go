// Why: the fast-build snapshot must refuse a source file edited while the build
// ran. The build compiled the file's normalized text (source.Normalize: no
// byte-order mark, LF line ends), not its disk bytes, so raw bytes alone
// cannot be compared with it; and a file whose stat matched the stat manifest
// was never read at all (SourceMap.AddLazy), so the only record of what was
// compiled is its source.File.Hash. Reading such a file's text when the
// snapshot starts would compare the disk with itself.
//
// What: fastDiskMatchesCompiled.
//
// How: the snapshot captures each source's File.Hash, never its text. The disk
// bytes, read again when the snapshot only had a stat hint's hash and then
// required to still hash to it, are normalized and hashed as File.Hash is
// (fileReadDomain over the text); the file matches when that hash is the one
// captured.

package driver

import (
	"os"

	"mk/internal/source"
)

// fastDiskMatchesCompiled reports whether the file at p, whose raw bytes hash
// to h under fastBuildFileDom in the fast-build snapshot, holds the text whose
// source.File.Hash is compiled. raw holds the bytes h was computed over when
// haveRaw is set; otherwise the file is read again, and bytes that no longer
// hash to h fail.
func fastDiskMatchesCompiled(p string, h source.Hash, raw []byte, haveRaw bool, compiled source.Hash) bool {
	if !haveRaw {
		b, err := os.ReadFile(p)
		if err != nil || source.HashBytes(fastBuildFileDom, b) != h {
			return false
		}
		raw = b
	}
	return source.HashBytes(fileReadDomain, []byte(source.Normalize(raw))) == compiled
}
