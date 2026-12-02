// Why: machoArchiveFor reads a static link's file before any tool does, so
// it must take the right slice of a universal file and fail, never panic,
// on a file that is cut short or lies about its sizes.
//
// What: TestMachoArchiveFor (thin and universal archives, each fault) and
// TestMachoArchiveForTruncated (every prefix of a universal archive); the
// helper arFile.
//
// How: archives and objects are written byte by byte: an object member is
// just the 8 bytes of a Mach-O or ELF header, all machoArchiveFor reads.

package driver

import (
	"bytes"
	"debug/macho"
	"encoding/binary"
	"fmt"
	"strings"
	"testing"
)

// arFile is an ar archive of the members, named m0.o, m1.o, ...
func arFile(members ...[]byte) []byte {
	b := []byte("!<arch>\n")
	for i, m := range members {
		b = append(b, fmt.Sprintf("%-16s%-12s%-6s%-6s%-8s%-10d`\n", fmt.Sprintf("m%d.o", i), "0", "0", "0", "644", len(m))...)
		b = append(b, m...)
		if len(m)%2 == 1 {
			b = append(b, '\n')
		}
	}
	return b
}

// machoHeader is the start of a 64-bit Mach-O object for cpu.
func machoHeader(cpu macho.Cpu) []byte {
	b := make([]byte, 8)
	binary.LittleEndian.PutUint32(b, macho.Magic64)
	binary.LittleEndian.PutUint32(b[4:], uint32(cpu))
	return b
}

// TestMachoArchiveFor: a thin archive is its own archive; a universal
// file gives the slice of the architecture asked for, by CPU and subtype
// (arm64e and x86_64h are other architectures, capability bits aside); and each fault names
// what is wrong.
func TestMachoArchiveFor(t *testing.T) {
	t.Parallel()
	arm, x86 := arFile(machoHeader(macho.CpuArm64)), arFile(machoHeader(macho.CpuAmd64), []byte("BC\xc0\xde bitcode"))
	fat := universalFile(false, fatSlice{uint32(macho.CpuAmd64), 3, x86}, fatSlice{uint32(macho.CpuArm64), 0, arm})
	for _, tc := range []struct {
		name string
		raw  []byte
		arch string
		want []byte
	}{
		{"thin arm64", arm, "arm64", arm},
		{"thin x86_64 with a bitcode member", x86, "x86_64", x86},
		{"empty", []byte("!<arch>\n"), "arm64", []byte("!<arch>\n")},
		{"universal arm64", fat, "arm64", arm},
		{"universal x86_64", fat, "x86_64", x86},
		{"arm64e before arm64", universalFile(false, fatSlice{uint32(macho.CpuArm64), 2, x86}, fatSlice{uint32(macho.CpuArm64), 0, arm}), "arm64", arm},
		{"arm64 with a capability bit", universalFile(false, fatSlice{uint32(macho.CpuArm64), 0x80000000, arm}), "arm64", arm},
		{"x86_64h before x86_64", universalFile(false, fatSlice{uint32(macho.CpuAmd64), 8, arm}, fatSlice{uint32(macho.CpuAmd64), 3, x86}), "x86_64", x86},
	} {
		got, err := machoArchiveFor(tc.raw, tc.arch)
		if err != nil || !bytes.Equal(got, tc.want) {
			t.Errorf("%s: %d bytes, %v; want the %d bytes of the archive", tc.name, len(got), err, len(tc.want))
		}
	}
	huge := universalFile(false, fatSlice{uint32(macho.CpuArm64), 0, arm})
	binary.BigEndian.PutUint32(huge[4:], 0xffffffff)
	offEnd := universalFile(false, fatSlice{uint32(macho.CpuArm64), 0, arm})
	binary.BigEndian.PutUint32(offEnd[8+8:], 0xfffffff0) // the slice's offset
	for _, tc := range []struct {
		name string
		raw  []byte
		arch string
		want string
	}{
		{"no slice", universalFile(false, fatSlice{uint32(macho.CpuAmd64), 3, x86}), "arm64", "holds x86_64, not arm64"},
		{"no slices at all", universalFile(false), "arm64", "holds no slice, not arm64"},
		{"arm64e only", universalFile(false, fatSlice{uint32(macho.CpuArm64), 2, arm}), "arm64", "holds arm64e, not arm64"},
		{"x86_64h only", universalFile(false, fatSlice{uint32(macho.CpuAmd64), 8, x86}), "x86_64", "holds x86_64h, not x86_64"},
		{"64-bit header", universalFile(true, fatSlice{uint32(macho.CpuArm64), 0, arm}), "arm64", "64-bit header"},
		{"slice not ar", universalFile(false, fatSlice{uint32(macho.CpuArm64), 0, []byte("text")}), "arm64", "its arm64 slice: not an ar archive"},
		{"arch count past the end", huge, "arm64", "cut short"},
		{"offset past the end", offEnd, "arm64", "past the end"},
		{"not an archive", []byte("plain text"), "arm64", "not an ar archive"},
		{"member for x86_64", x86, "arm64", "member m0.o is built for x86_64, not arm64"},
		{"ELF member", arFile([]byte("\x7fELF\x02\x01\x01\x00")), "x86_64", "member m0.o is an ELF object"},
		{"Mach-O member cut short", arFile([]byte("\xcf\xfa\xed\xfe")), "arm64", "cut short"},
	} {
		if got, err := machoArchiveFor(tc.raw, tc.arch); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: %d bytes, %v; want an error with %q", tc.name, len(got), err, tc.want)
		}
	}
}

// TestMachoArchiveForTruncated: every prefix of a universal archive, and
// every one with a byte of its header changed, gives the slice or an
// error, never a panic.
func TestMachoArchiveForTruncated(t *testing.T) {
	t.Parallel()
	arm := arFile(machoHeader(macho.CpuArm64), machoHeader(macho.CpuArm64))
	fat := universalFile(false, fatSlice{uint32(macho.CpuAmd64), 3, arFile(machoHeader(macho.CpuAmd64))}, fatSlice{uint32(macho.CpuArm64), 0, arm})
	for n := 0; n <= len(fat); n++ {
		if b, err := machoArchiveFor(fat[:n], "arm64"); err == nil && !bytes.Equal(b, arm) {
			t.Fatalf("prefix %d: %d bytes and no error", n, len(b))
		}
	}
	for i := 0; i < 48; i++ {
		for _, v := range []byte{0x00, 0x7f, 0xff} {
			c := append([]byte(nil), fat...)
			c[i] = v
			machoArchiveFor(c, "arm64")
			machoArchiveFor(c, "x86_64")
		}
	}
}
