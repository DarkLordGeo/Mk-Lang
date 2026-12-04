// Why: atomic.SharedBytes must perform exact-width, tear-free, mixed-width
// operations on every target (x86_64 and aarch64), under dev, release, and
// --backend=native, rejecting invalid orders at compile time and panicking on
// out-of-bounds or misaligned offsets at run time.
// What: TestSharedBytesBlocks, TestSharedBytesNativeBackend,
// TestSharedBytesTargets, TestSharedBytesOrderRejected, and
// TestSharedBytesBoundsAndAlignmentPanics.
// How: mirrors std-atomic128_test.go using mk test --std=std.atomic -run
// "SharedBytes ", cross-target mk build, mk check for E0706, and child-process
// exit-code checks for OOB/misaligned panics.

package std

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func sharedBytesCount(t *testing.T) int {
	t.Helper()
	b, err := os.ReadFile(filepath.FromSlash("atomic/tests_shared_bytes.mk"))
	if err != nil {
		t.Fatal(err)
	}
	return strings.Count(strings.ReplaceAll(string(b), "\r\n", "\n"), "\ntest \"SharedBytes ")
}

func sharedBytesTest(t *testing.T, root, stdDir string, extra ...string) {
	t.Helper()
	args := append([]string{"test", "--std=std.atomic", "-run", "SharedBytes "}, extra...)
	out, status := mkCmd(t, root, stdDir, args...)
	if strings.Contains(out, "no usable LLVM") {
		t.Skipf("needs the LLVM toolchain: %s", out)
	}
	if status != 0 || !strings.Contains(out, " 0 failed") || !strings.Contains(out, fmt.Sprintf("%d passed", sharedBytesCount(t))) {
		t.Errorf("mk %s: status %d\n%s", strings.Join(args, " "), status, out)
	}
}

func TestSharedBytesBlocks(t *testing.T) {
	root, stdDir := missStd(t)
	for _, profile := range []string{"dev", "release"} {
		for _, n := range syncCarriers {
			t.Run(fmt.Sprintf("%s/carriers=%d", profile, n), func(t *testing.T) {
				t.Setenv("MK_CARRIERS", fmt.Sprint(n))
				if profile == "release" {
					sharedBytesTest(t, root, stdDir, "-release")
				} else {
					sharedBytesTest(t, root, stdDir)
				}
			})
		}
	}
}

func TestSharedBytesNativeBackend(t *testing.T) {
	root, stdDir := missStd(t)
	t.Setenv("MK_CARRIERS", "8")
	sharedBytesTest(t, root, stdDir, "--backend=native")
}

const sharedBytesEvery = `import std.atomic

align(8) struct Buf {
    bytes: [64]u8
}

Every(): u64 {
    var b := Buf(bytes: [0; 64])
    sb := atomic.SharedBytes.FromMut(mut b.bytes[..])
    sb.Store8(0, 1, atomic.Unordered)
    sb.Store8(1, 2, atomic.SeqCst)
    sb.Store16(2, 3, atomic.Unordered)
    sb.Store16(4, 4, atomic.SeqCst)
    sb.Store32(8, 5, atomic.Unordered)
    sb.Store32(12, 6, atomic.SeqCst)
    sb.Store64(16, 7, atomic.Unordered)
    sb.Store64(24, 8, atomic.SeqCst)
    var t: u64 = 0
    t += u64(sb.Load8(0, atomic.Unordered)) + u64(sb.Load8(1, atomic.SeqCst))
    t += u64(sb.Swap8(0, 9)) + u64(sb.FetchAdd8(0, 1)) + u64(sb.FetchSub8(0, 1))
    t += u64(sb.FetchAnd8(0, 0xFF)) + u64(sb.FetchOr8(0, 1)) + u64(sb.FetchXor8(0, 1))
    t += u64(sb.CompareExchange8(0, 9, 10).value)
    t += u64(sb.Load16(2, atomic.Relaxed)) + u64(sb.Load16(4, atomic.Acquire))
    t += u64(sb.Swap16(2, 9)) + u64(sb.FetchAdd16(2, 1)) + u64(sb.FetchSub16(2, 1))
    t += u64(sb.FetchAnd16(2, 0xFF)) + u64(sb.FetchOr16(2, 1)) + u64(sb.FetchXor16(2, 1))
    t += u64(sb.CompareExchange16(2, 9, 10).value)
    t += u64(sb.Load32(8, atomic.Unordered)) + u64(sb.Load32(12, atomic.SeqCst))
    t += u64(sb.Swap32(8, 9)) + u64(sb.FetchAdd32(8, 1)) + u64(sb.FetchSub32(8, 1))
    t += u64(sb.FetchAnd32(8, 0xFF)) + u64(sb.FetchOr32(8, 1)) + u64(sb.FetchXor32(8, 1))
    t += u64(sb.CompareExchange32(8, 9, 10).value)
    t += sb.Load64(16, atomic.Unordered) + sb.Load64(24, atomic.SeqCst)
    t += sb.Swap64(16, 9) + sb.FetchAdd64(16, 1) + sb.FetchSub64(16, 1)
    t += sb.FetchAnd64(16, 0xFF) + sb.FetchOr64(16, 1) + sb.FetchXor64(16, 1)
    t += sb.CompareExchange64(16, 9, 10).value
    sb.Copy8(32, &sb, 0, 8)
    sb.Fill8(40, 1, 4)
    sb.Copy16(32, &sb, 0, 4)
    sb.Fill16(40, 2, 2)
    sb.Copy32(32, &sb, 0, 2)
    sb.Fill32(40, 3, 2)
    sb.Copy64(32, &sb, 0, 1)
    sb.Fill64(48, 4, 2)
    return t + sb.Load64(48, atomic.Unordered)
}
`

func TestSharedBytesTargets(t *testing.T) {
	hosted := sharedBytesEvery + "\nexport Main(sys: &System): WriteError!void {\n    n := Every()\n    try sys.Print(\"{n}\\n\", (n,))\n}\n"
	free := sharedBytesEvery + "\nexport extern MkEntry() {\n    _ = Every()\n}\n"
	for _, tc := range []struct {
		target string
		src    string
	}{
		{"x86_64-linux", hosted},
		{"aarch64-linux", hosted},
		{"aarch64-macos", hosted},
		{"x86_64-freestanding", free},
	} {
		t.Run(tc.target, func(t *testing.T) {
			root := t.TempDir()
			stdDir := copyStd(t, root, nil)
			if err := os.WriteFile(filepath.Join(root, "main.mk"), []byte(tc.src), 0o644); err != nil {
				t.Fatal(err)
			}
			out, code := mkCmd(t, root, stdDir, "build", "--target", tc.target, "-o", filepath.Join(root, "out.bin"), "main.mk")
			if strings.Contains(out, "no usable LLVM") {
				t.Skipf("needs the LLVM toolchain: %s", out)
			}
			if code != 0 {
				t.Errorf("build --target %s failed (exit %d):\n%s", tc.target, code, out)
			}
		})
	}
}

func TestSharedBytesOrderRejected(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name string
		body string
	}{
		{"Load8 Release", "    _ = sb.Load8(0, atomic.Release)\n"},
		{"Load32 AcqRel", "    _ = sb.Load32(0, atomic.AcqRel)\n"},
		{"Store16 Acquire", "    sb.Store16(0, 1, atomic.Acquire)\n"},
		{"Store64 AcqRel", "    sb.Store64(0, 1, atomic.AcqRel)\n"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			src := "import std.atomic\n\nProbe() {\n    var b: [16]u8 = [0; 16]\n    sb := atomic.SharedBytes.FromMut(mut b[..])\n" + tc.body + "}\n\nexport Main(sys: &System) {\n}\n"
			out, code := checkTree(t, nil, src)
			if code == 0 || !strings.Contains(out, "E0706") {
				t.Errorf("%s: want E0706, got exit %d:\n%s", tc.name, code, out)
			}
		})
	}
}

func TestSharedBytesBoundsAndAlignmentPanics(t *testing.T) {
	cases := []struct {
		name string
		call string
		want string
	}{
		{"misaligned Store16", "sb.Store16(1, 0, atomic.Unordered)", "misaligned"},
		{"misaligned Load32", "_ = sb.Load32(2, atomic.Unordered)", "misaligned"},
		{"misaligned Load64", "_ = sb.Load64(4, atomic.SeqCst)", "misaligned"},
		{"oob Load32", "_ = sb.Load32(16, atomic.Unordered)", "out of range"},
		{"oob Fill64", "sb.Fill64(12, 0, 2)", "out of bounds"},
		{"negative count Copy8", "sb.Copy8(0, &sb, 0, -1)", "negative count"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			stdDir := copyStd(t, root, nil)
			src := "import std.atomic\n\nalign(8) struct Buf {\n    bytes: [16]u8\n}\n\nexport Main(sys: &System) {\n    var b := Buf(bytes: [0; 16])\n    sb := atomic.SharedBytes.FromMut(mut b.bytes[..])\n    " + tc.call + "\n    _ = sys\n}\n"
			if err := os.WriteFile(filepath.Join(root, "main.mk"), []byte(src), 0o644); err != nil {
				t.Fatal(err)
			}
			out, code := mkCmd(t, root, stdDir, "run", "main.mk")
			if strings.Contains(out, "no usable LLVM") {
				t.Skipf("needs the LLVM toolchain: %s", out)
			}
			if code == 0 || !strings.Contains(out, tc.want) {
				t.Errorf("%s: want panic containing %q, got exit %d:\n%s", tc.name, tc.want, code, out)
			}
		})
	}
}
