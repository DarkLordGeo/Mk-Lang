// Why: Windows stat data can be identical after a rewrite or replacement.
// What: changeIdentity for Windows.
// How: treat the identity as unavailable so callers verify the contents.

package cache

import "os"

func changeIdentity(os.FileInfo) ([2]uint64, bool) { return [2]uint64{}, false }
