// Why: a static library for macOS usually ships as a universal archive, one
// ar archive per architecture behind a fat header, and the driver reads an
// archive's members (their static constructors, thread-local storage and
// the names they call) before ld64.lld runs. It must read the build
// target's slice, and refuse a file it cannot read rather than skip it: a
// skipped archive hides those faults and drops the libraries its members
// need.
//
// What: machoArchiveFor (the ar archive a macOS static link's file holds
// for one architecture), machoArchiveLink (its fault, E0202 at the link's
// path), and machoSliceFor and machoArchName, which pick and name a
// universal file's slices for this reader and dylibExports.
//
// How: a universal file's 32-bit fat header lists each slice's CPU type,
// offset and size, big-endian; the slice ld64.lld takes for the target is
// taken: its CPU type and its subtype (arm64's 0, x86_64's 3, the
// capability bits of the high byte aside), so an arm64e or x86_64h slice
// is another architecture's. The 64-bit fat
// header (0xcafebabf) is refused, since ld64.lld does not read it. The
// archive must then be one arMembers reads, and no member may be a Mach-O
// object for another CPU or an ELF object.

package driver

import (
	"bytes"
	"debug/macho"
	"encoding/binary"
	"errors"
	"fmt"
	"strings"

	"mk/internal/diag"
)

// The magics of a universal file's header, read big-endian.
const (
	fatMagic   = 0xcafebabe
	fatMagic64 = 0xcafebabf
)

// machoArchiveFor is the ar archive raw holds for the ld64 architecture
// arch ("arm64", "x86_64"): raw itself, or a universal file's slice for
// arch. It fails when there is none, when it is not an ar archive, or when
// a member is an object for another CPU or for another format.
func machoArchiveFor(raw []byte, arch string) ([]byte, error) {
	b := raw
	if len(raw) >= 4 {
		switch binary.BigEndian.Uint32(raw) {
		case fatMagic64:
			return nil, errors.New("it is a universal file with the 64-bit header (0xcafebabf), which ld64.lld does not read: join the slices with lipo's 32-bit header")
		case fatMagic:
			s, err := fatSliceFor(raw, arch)
			if err != nil {
				return nil, err
			}
			b = s
		}
	}
	members, err := arMembers(b)
	if err != nil {
		if len(b) != len(raw) {
			return nil, fmt.Errorf("its %s slice: %v", arch, err)
		}
		return nil, err
	}
	for _, m := range members {
		switch {
		case isMachO(m.data):
			if len(m.data) < 8 {
				return nil, fmt.Errorf("member %s is a Mach-O header cut short", m.name)
			}
			if cpu := macho.Cpu(binary.LittleEndian.Uint32(m.data[4:])); cpu != machoCPU(arch) {
				return nil, fmt.Errorf("member %s is built for %s, not %s", m.name, machoCPUName(cpu), arch)
			}
		case bytes.HasPrefix(m.data, []byte("\x7fELF")):
			return nil, fmt.Errorf("member %s is an ELF object, not a Mach-O one", m.name)
		}
	}
	return b, nil
}

// fatSliceFor is the slice for the ld64 architecture arch of the universal
// file raw, whose header is the 32-bit one.
func fatSliceFor(raw []byte, arch string) ([]byte, error) {
	const entry = 20 // cputype, cpusubtype, offset, size, align
	if len(raw) < 8 {
		return nil, errors.New("its universal header is cut short")
	}
	n := uint64(binary.BigEndian.Uint32(raw[4:]))
	if uint64(len(raw)) < 8+entry*n {
		return nil, errors.New("its universal header is cut short")
	}
	var have []string
	for i := uint64(0); i < n; i++ {
		e := raw[8+entry*i:]
		c, sub := macho.Cpu(binary.BigEndian.Uint32(e)), binary.BigEndian.Uint32(e[4:])
		if !machoSliceFor(c, sub, arch) {
			have = append(have, machoArchName(c, sub))
			continue
		}
		off, size := uint64(binary.BigEndian.Uint32(e[8:])), uint64(binary.BigEndian.Uint32(e[12:]))
		if off+size > uint64(len(raw)) {
			return nil, fmt.Errorf("its %s slice lies past the end of the file", arch)
		}
		return raw[off : off+size], nil
	}
	held := "no slice"
	if len(have) > 0 {
		held = strings.Join(have, ", ")
	}
	return nil, fmt.Errorf("the universal file holds %s, not %s", held, arch)
}

// cpuSubtypeMask is the low bits of a CPU subtype; the high byte holds
// capability bits (CPU_SUBTYPE_MASK, 0xff000000).
const cpuSubtypeMask = 0x00ffffff

// machoSubtypeAll is the subtype of the ld64 architecture arch:
// CPU_SUBTYPE_ARM64_ALL (0) or CPU_SUBTYPE_X86_64_ALL (3).
func machoSubtypeAll(arch string) uint32 {
	if arch == "arm64" {
		return 0
	}
	return 3
}

// machoSliceFor reports whether a universal file's slice of CPU type cpu
// and subtype sub is the one ld64.lld reads for arch.
func machoSliceFor(cpu macho.Cpu, sub uint32, arch string) bool {
	return cpu == machoCPU(arch) && sub&cpuSubtypeMask == machoSubtypeAll(arch)
}

// machoArchName is the architecture's name of a slice: arm64e and x86_64h
// by their subtypes, else the CPU's (machoCPUName).
func machoArchName(cpu macho.Cpu, sub uint32) string {
	switch {
	case cpu == macho.CpuArm64 && sub&cpuSubtypeMask == 2:
		return "arm64e"
	case cpu == macho.CpuAmd64 && sub&cpuSubtypeMask == 8:
		return "x86_64h"
	}
	return machoCPUName(cpu)
}

// machoArchiveLink is machoArchiveFor for the static link l of a macOS bin,
// whose file's bytes are raw: the archive the plan reads, or E0202 reason
// link at the link's path.
func machoArchiveLink(l pkgLink, raw []byte) ([]byte, *diag.Diagnostic) {
	b, err := machoArchiveFor(raw, machoArchOf(l.Target))
	if err != nil {
		return nil, linkFail(l, ".path", "link %s: %s is not an archive mk links for %s: %v", l.Name, l.Path, l.Target, err)
	}
	return b, nil
}
