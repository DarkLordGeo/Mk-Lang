// Why: on Windows creation time is not a change identity.
// What: tests for Windows stat hints and the executable hash memo.
// How: compare records across rewrites and changes to file times.

package cache

import (
	"os"
	"path/filepath"
	"syscall"
	"testing"
	"time"
)

// setCreationLater gives the file at p a creation time one hour after the one
// in old, as a recreate outside NTFS's 15-second tunnelling window would; a
// recreate inside it inherits the old creation time.
func setCreationLater(t *testing.T, p string, old os.FileInfo) {
	t.Helper()
	d, ok := old.Sys().(*syscall.Win32FileAttributeData)
	if !ok {
		t.Fatal("no Win32FileAttributeData")
	}
	name, err := syscall.UTF16PtrFromString(p)
	if err != nil {
		t.Fatal(err)
	}
	const fileWriteAttributes = 0x100
	h, err := syscall.CreateFile(name, fileWriteAttributes, syscall.FILE_SHARE_READ|syscall.FILE_SHARE_WRITE, nil, syscall.OPEN_EXISTING, syscall.FILE_ATTRIBUTE_NORMAL, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer syscall.CloseHandle(h)
	ct := syscall.NsecToFiletime(d.CreationTime.Nanoseconds() + 3600e9)
	if err := syscall.SetFileTime(h, &ct, nil, nil); err != nil {
		t.Fatal(err)
	}
}

func TestFileHashWindows_SameStatRewrite(t *testing.T) {
	s := openTest(t, Options{})
	dir := t.TempDir()
	p := filepath.Join(dir, "compiler.exe")
	old := time.Now().Add(-time.Hour).Truncate(time.Second)
	writeAged(t, dir, "compiler.exe", "aaaa", old)
	first, err := s.FileHash(p)
	if err != nil {
		t.Fatal(err)
	}
	writeAged(t, dir, "compiler.exe", "bbbb", old)
	second, err := s.FileHash(p)
	if err != nil {
		t.Fatal(err)
	}
	if second == first {
		t.Fatal("executable hash stayed unchanged after a same-stat rewrite")
	}
}

func TestHintWindows_RejectsCreationTimeRecord(t *testing.T) {
	dir := t.TempDir()
	writeAged(t, dir, "a.mk", "aaaa", time.Now().Add(-time.Hour))
	fi := dirInfo(t, dir, "a.mk")
	s := openTest(t, Options{})
	h := s.LoadHints(dir)
	attrs := fi.Sys().(*syscall.Win32FileAttributeData)
	h.recs["a.mk"] = hintRec{
		size:    fi.Size(),
		mtime:   fi.ModTime().UnixNano(),
		ident:   [2]uint64{uint64(attrs.CreationTime.Nanoseconds()), 0},
		hash:    testKey(1),
		written: s.Now().UnixNano(),
	}
	if _, ok := h.Lookup("a.mk", fi); ok {
		t.Fatal("an old record with a matching Windows creation time hit")
	}
}
