// Why: the stat hint needs a changeIdentity on every system it builds on.
// What: an empty changeIdentity for systems mk does not host on (neither
// Windows, Linux nor macOS).
// How: with no strong change identity, callers verify the contents.

//go:build !windows && !linux && !darwin

package cache

import "os"

// changeIdentity is empty here.
func changeIdentity(os.FileInfo) ([2]uint64, bool) { return [2]uint64{}, false }
