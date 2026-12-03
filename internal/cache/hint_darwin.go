// Why: on macOS a stat hint can see edits that restore the mtime, because
// ctime changes on every write.
// What: changeIdentity for macOS: ctime and the inode.
// How: both come from the Lstat that DirEntry.Info does, so no extra system
// call is made.

package cache

import (
	"os"
	"syscall"
)

// changeIdentity returns the file's ctime (nanoseconds) and inode. Any write,
// a chmod and an mtime restored by utimes all change ctime.
func changeIdentity(fi os.FileInfo) ([2]uint64, bool) {
	if st, ok := fi.Sys().(*syscall.Stat_t); ok && st != nil {
		return [2]uint64{uint64(st.Ctimespec.Nano()), st.Ino}, true
	}
	return [2]uint64{}, false
}
