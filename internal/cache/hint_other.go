// Why: the stat hint needs a changeIdentity on every system it builds on.
// What: an empty changeIdentity for systems mk does not host on (neither
// Windows, Linux nor macOS).
// How: with no change identity, size, mtime and the racy rule decide alone.

//go:build !windows && !linux && !darwin

package cache

import "os"

// changeIdentity is empty here.
func changeIdentity(fi os.FileInfo) [2]uint64 { return [2]uint64{} }
