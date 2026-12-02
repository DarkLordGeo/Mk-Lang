// Why: CodeRegion.Decommit and CodeSlice.Decommit exist so a JIT can give
// code pages back; on Windows, where a section's page keeps its commit
// charge, they must at least not bring pages into memory that were never
// there, and the Commit that takes a page back must not touch pages that
// never held anything.
//
// What: TestVm_CodeDecommitWindowsPeak, the peak working set of a program
// that decommits, commits or writes 64 MiB of a code region in each way,
// against a run that only makes the regions.
//
// How: builds one program whose first argument picks what it does, runs it
// once per mode and reads its PeakWorkingSetSize (K32GetProcessMemoryInfo)
// after it exits, through a handle opened while it ran; pointers go through
// reflect, so no unsafe import. The write mode shows the reading sees 64 MiB.

//go:build windows

package std

import (
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"syscall"
	"testing"
)

var vmDecMemProc = syscall.NewLazyDLL("kernel32.dll").NewProc("K32GetProcessMemoryInfo")

// vmDecPeakWS runs exe with args and returns its exit status, its output and
// its peak working set in bytes (PROCESS_MEMORY_COUNTERS.PeakWorkingSetSize).
func vmDecPeakWS(t *testing.T, exe string, args ...string) (int, string, uint64) {
	t.Helper()
	cmd := exec.Command(exe, args...)
	cmd.Dir = filepath.Dir(exe)
	var out strings.Builder
	cmd.Stdout, cmd.Stderr = &out, &out
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	const queryLimited = 0x1000
	h, err := syscall.OpenProcess(queryLimited, false, uint32(cmd.Process.Pid))
	if err != nil {
		cmd.Wait()
		t.Fatalf("OpenProcess: %v", err)
	}
	defer syscall.CloseHandle(h)
	status := 0
	if err := cmd.Wait(); err != nil {
		ee, ok := err.(*exec.ExitError)
		if !ok {
			t.Fatal(err)
		}
		status = ee.ExitCode()
	}
	// PROCESS_MEMORY_COUNTERS: cb and PageFaultCount (u32), then eight
	// SIZE_Ts, PeakWorkingSetSize the first. Little-endian, so cb is the low
	// half of the first word.
	pmc := make([]uint64, 9)
	pmc[0] = 72
	r, _, e := vmDecMemProc.Call(uintptr(h), reflect.ValueOf(pmc).Pointer(), 72)
	runtime.KeepAlive(pmc)
	if r == 0 {
		t.Fatalf("GetProcessMemoryInfo: %v", e)
	}
	return status, out.String(), pmc[1]
}

// vmDecSrc does, by its first argument, with 64 MiB code regions:
//
//	0  New and Reserve plus Commit, nothing else (the baseline)
//	1  New, then Decommit of the whole untouched region
//	2  Reserve, Commit, then Decommit of the whole untouched region
//	3  Reserve, Split whole, then the slice's Commit and Decommit
//	4  New, Decommit, then Commit of the first MiB, which reads zero
//	5  Reserve, then Commit of the whole region (nothing written)
//	6  New, then a byte written to every page (the reading must see it)
const vmDecSrc = `import std.raw
import std.vm

const Size: int = 64 << 20
const MiB: int = 1 << 20

// ReadsZero is whether the first, middle and last words of each page of
// [offset, offset + len) of c read zero through the executable view.
ReadsZero(c: &vm.CodeRegion, offset: int, len: int): bool {
    unsafe "the pages were just committed: the executable view reads them" {
        ps := vm.PageSize()
        for p in 0..len / ps {
            for k in [0, ps / 2, ps - 8] {
                if raw.Read(raw.FromAddr[u64](c.Entry(offset + p * ps + k))) != 0 {
                    return false
                }
            }
        }
    }
    return true
}

export Main(sys: &System): vm.Error|WriteError|ParseError!void {
    mode := try sys.args[1].ParseInt()
    unsafe "code regions this program owns" {
        if mode == 0 {
            var a := try vm.CodeRegion.New(Size)
            a.Release()
            var b := try vm.CodeRegion.Reserve(Size)
            onerr b.Release()
            try b.Commit(0, MiB)
            b.Release()
        } else if mode == 1 {
            var c := try vm.CodeRegion.New(Size)
            onerr c.Release()
            try c.Decommit(0, Size)
            c.Release()
        } else if mode == 2 {
            var c := try vm.CodeRegion.Reserve(Size)
            onerr c.Release()
            try c.Commit(0, Size)
            try c.Decommit(0, Size)
            c.Release()
        } else if mode == 3 {
            var c := try vm.CodeRegion.Reserve(Size)
            onerr c.Release()
            var s := try c.Split(0, Size)
            onerr s.Done()
            try s.Commit(0, Size)
            try s.Decommit(0, Size)
            s.Done()
            c.Release()
        } else if mode == 4 {
            var c := try vm.CodeRegion.New(Size)
            onerr c.Release()
            try c.Decommit(0, Size)
            try c.Commit(0, MiB)
            if !ReadsZero(&c, 0, MiB) {
                Panic("a page committed again did not read zero")
            }
            c.Release()
        } else if mode == 5 {
            var c := try vm.CodeRegion.Reserve(Size)
            onerr c.Release()
            try c.Commit(0, Size)
            c.Release()
        } else {
            var c := try vm.CodeRegion.New(Size)
            onerr c.Release()
            var w := try c.Edit()
            var b := w.Bytes()
            ps := vm.PageSize()
            for p in 0..Size / ps {
                b[p * ps] = 1
            }
            w.Done()
            c.Release()
        }
    }
    try sys.Print("DECOMMIT_OK {mode}\n", (mode))
}
`

func TestVm_CodeDecommitWindowsPeak(t *testing.T) {
	root, stdDir := missStd(t)
	dir := filepath.Join(root, "pkg")
	if err := os.MkdirAll(filepath.Join(dir, "app"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "pkg.mk"), []byte(auditVmPkg), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "app", "main.mk"), []byte(vmDecSrc), 0o644); err != nil {
		t.Fatal(err)
	}
	exe := filepath.Join(dir, "codedecommit.exe")
	if out, st := mkCmd(t, dir, stdDir, "build", "--release", "-o", exe, "."); st != 0 {
		if strings.Contains(out, "no usable LLVM") {
			t.Skipf("needs LLVM toolchain: %s", out)
		}
		t.Fatalf("mk build: status %d\n%s", st, out)
	}
	run := func(mode string) uint64 {
		st, out, peak := vmDecPeakWS(t, exe, mode)
		if st != 0 || !strings.Contains(out, "DECOMMIT_OK "+mode) {
			t.Fatalf("mode %s: exit %d\n%s", mode, st, out)
		}
		t.Logf("mode %s: peak working set %.1f MiB", mode, float64(peak)/(1<<20))
		return peak
	}
	const mib = 1 << 20
	base := run("0")
	if wrote := run("6"); wrote < base+48*mib {
		t.Fatalf("writing every page of 64 MiB peaked at %d bytes, baseline %d: the reading does not see the pages", wrote, base)
	}
	for _, c := range []struct{ mode, what string }{
		{"1", "Decommit of a whole untouched region from New"},
		{"2", "Decommit of a whole untouched region from Reserve after Commit"},
		{"3", "CodeSlice.Decommit of a whole untouched slice"},
		{"4", "Decommit of a whole region, then Commit of its first MiB"},
		{"5", "Commit of a whole reserved region"},
	} {
		if peak := run(c.mode); peak > base+16*mib {
			t.Errorf("%s: peak working set %.1f MiB, baseline %.1f MiB: it brought untouched pages into memory", c.what, float64(peak)/mib, float64(base)/mib)
		}
	}
}
