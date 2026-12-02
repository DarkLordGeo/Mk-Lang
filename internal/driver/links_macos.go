// Why: a macOS program reaches Apple's frameworks (Metal, CoreText, AppKit,
// QuartzCore), system dylibs such as libobjc and third-party dylibs and
// archives, and the build machine has no macOS SDK to find them in.
//
// What: pkg.Link for aarch64-macos and x86_64-macos: the kind "framework",
// validateMacosLink (the manifest step's check of a macOS link),
// machoNameFault, the plan's macOS libraries (machoLib, addMacho,
// finishMacho, machoInputs, machoKeys), and the reading of Mach-O archive
// members (machoMemberSymbols, machoMemberFault).
//
// How: a dynamic or framework link names the library's .tbd stub (copied
// from an SDK or written by hand) or the .dylib itself, which ld64.lld reads
// as an input; the executable loads the library by the install name the
// file records. The libraries go on the link line after libSystem's stub,
// in the graph's order, so a name std's libSystem list holds stays
// libSystem's: every framework, since the Objective-C runtime reaches its
// classes by a name no extern spells, and any other library only when it
// supplies a name the bin uses. A dylib whose install name is
// @executable_path/<file> is copied beside the executable, as a named DLL
// is on Windows. A static link's .a (thin, or a universal file whose
// target slice mk reads) follows the objects, as on Linux.

package driver

import (
	"bytes"
	"debug/macho"
	"encoding/binary"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"

	"mk/internal/diag"
	"mk/internal/source"
	"mk/internal/toolchain"
	"mk/internal/types"
)

// linkFramework is an Apple framework, macOS targets only: the link's name
// is the framework's ("Metal"), its path the framework's stub.
const linkFramework = "framework"

// macosLinkTarget reports whether target is a macOS target's name.
func macosLinkTarget(target string) bool {
	return target == types.Aarch64Macos.Name || target == types.X86_64Macos.Name
}

// machoArchOf is ld64's architecture of a macOS target's name.
func machoArchOf(target string) string {
	if target == types.Aarch64Macos.Name {
		return "arm64"
	}
	return "x86_64"
}

// validateMacosLink checks a link for a macOS target, or a framework link
// for any target, past the kind and target checks of validateLinks: a
// framework is macOS's alone; a dynamic or framework link names a .tbd or
// .dylib that is built for the target, whose install name the link's name
// matches and that needs no run-path; a static one names a .a that holds
// an ar archive for the target (machoArchiveFor). Each fault is fail's, at
// the field.
func validateMacosLink(l Link, t *srcTree, fail func(field, format string, args ...any)) {
	f := l.Field
	if l.Kind == linkFramework && !macosLinkTarget(l.Target) {
		fail(f+".kind", "link %s: kind \"framework\" is for the macOS targets (aarch64-macos, x86_64-macos), not %q", l.Name, l.Target)
		return
	}
	ext := strings.ToLower(path.Ext(l.Path))
	allowed := []string{".tbd", ".dylib"}
	if l.Kind == linkStatic {
		allowed = []string{".a"}
	}
	switch {
	case l.Path == "" && l.Kind == linkStatic:
		fail(f+".path", "static link %s names no archive; path is the package's .a", l.Name)
		return
	case l.Path == "":
		fail(f+".path", "%s link %s names no file: mk reads no macOS SDK, so path is the library's .tbd stub or the .dylib itself", l.Kind, l.Name)
		return
	case !slices.Contains(allowed, ext) || l.Path == ext:
		fail(f+".path", "link %s: path %s is not one of %s for a %s link on %s", l.Name, l.Path, extList(allowed), l.Kind, l.Target)
		return
	case !packageRelative(l.Path):
		fail(f+".path", "link %s: path %s is not package-relative", l.Name, l.Path)
		return
	}
	raw, err := t.readFile(l.Path)
	if err != nil {
		if t.osRoot != "" {
			fail(f+".path", "link %s: %s does not exist (as spelled)", l.Name, l.Path)
		}
		return
	}
	if l.Kind == linkStatic {
		if _, err := machoArchiveFor(raw, machoArchOf(l.Target)); err != nil {
			fail(f+".path", "link %s: %s is not an archive mk links for %s: %v", l.Name, l.Path, l.Target, err)
		}
		return
	}
	lib, err := readMachoLib(raw, ext, machoArchOf(l.Target))
	if err != nil {
		fail(f+".path", "link %s: %s is not a library mk links for %s: %v", l.Name, l.Path, l.Target, err)
		return
	}
	if field, msg := machoNameFault(l, lib.install); msg != "" {
		fail(f+field, "%s", msg)
	}
}

// machoNameFault checks a dynamic or framework link against the install
// name its file records: the name is the install name's last element, a
// framework's install name lies in <name>.framework, and no install name
// needs a run-path search list (mk gives the executable none). It returns
// the field (".name", ".kind" or ".path") and the message, or "".
func machoNameFault(l Link, install string) (field, msg string) {
	if strings.HasPrefix(install, "@rpath/") {
		return ".path", fmt.Sprintf("link %s: %s has the install name %s, which needs a run-path search list, and mk gives the executable none: build the library with an absolute or @executable_path/ install name", l.Name, l.Path, install)
	}
	base := path.Base(install)
	fw := ""
	for _, seg := range strings.Split(path.Dir(install), "/") {
		if n, ok := strings.CutSuffix(seg, ".framework"); ok {
			fw = n
		}
	}
	named := l.Name != "" && !strings.ContainsAny(l.Name, `/\`) // else already a fault at name
	switch {
	case l.Kind == linkFramework && fw == "":
		return ".kind", fmt.Sprintf("link %s: %s has the install name %s, which is not a framework's; link it \"dynamic\"", l.Name, l.Path, install)
	case !named:
		return "", ""
	case l.Kind == linkFramework && (fw != l.Name || base != l.Name):
		return ".name", fmt.Sprintf("link %s: %s is the stub of framework %s (install name %s); name the link %s", l.Name, l.Path, fw, install, fw)
	case base != l.Name:
		return ".name", fmt.Sprintf("link %s: %s has the install name %s; name the link %s, the file the loader looks up", l.Name, l.Path, install, base)
	}
	return "", ""
}

// machoLib is one library of a macOS bin: the .tbd or .dylib a dynamic or
// framework link names, its install name and exports for the target, and
// the links that name it.
type machoLib struct {
	file    string // absolute
	install string
	funcs   map[string]bool
	data    map[string]bool
	labels  []string
	copy    string // the name it is copied under beside the executable, "" for none
	key     source.Hash
	used    bool // a framework, or it supplies a name the bin uses (finishMacho)
}

// addMacho adds the dynamic or framework link l of a macOS bin to the
// plan; links whose files record one install name are one library, read
// from the first one's file alone, and a framework if any of them is one. A
// fault is E0202 reason link at the link.
func (p *linkPlan) addMacho(l pkgLink) *diag.Diagnostic {
	ext := strings.ToLower(path.Ext(l.Path))
	if ext != ".tbd" && ext != ".dylib" {
		return linkFail(l, ".path", "link %s: path %q is not a .tbd or .dylib for a %s link on %s", l.Name, l.Path, l.Kind, l.Target)
	}
	raw, err := os.ReadFile(l.file())
	if err != nil {
		return linkFail(l, ".path", "link %s: cannot read %s: %s", l.Name, l.Path, pathErrText(err))
	}
	lib, err := readMachoLib(raw, ext, machoArchOf(l.Target))
	if err != nil {
		return linkFail(l, ".path", "link %s: %s is not a library mk links for %s: %v", l.Name, l.Path, l.Target, err)
	}
	if field, msg := machoNameFault(l.Link, lib.install); msg != "" {
		return linkFail(l, field, "%s", msg)
	}
	p.searched = append(p.searched, l.label())
	for _, m := range p.machos {
		if m.install == lib.install {
			// The link reads the first file only, so only its names count.
			m.labels = append(m.labels, l.label())
			m.used = m.used || l.Kind == linkFramework
			return nil
		}
	}
	abs, _ := filepath.Abs(l.file())
	h := source.NewHasher("mk.driver.macholib.v1")
	h.String(lib.install)
	h.Bytes(raw)
	m := &machoLib{file: abs, install: lib.install, funcs: lib.funcs, data: lib.data, labels: []string{l.label()}, key: h.Sum(),
		used: l.Kind == linkFramework}
	if ext == ".dylib" {
		for _, pre := range []string{"@executable_path/", "@loader_path/"} {
			if rest, ok := strings.CutPrefix(lib.install, pre); ok && rest != "" && !strings.Contains(rest, "/") {
				m.copy = rest
			}
		}
	}
	p.machos = append(p.machos, m)
	return nil
}

// finishMacho decides, once the plan's candidates are known, which
// libraries of a macOS bin go on the link line besides the frameworks
// (addMacho marks them used): each candidate name that std's libSystem
// list does not hold goes to the first library that exports it. A used dylib with an @executable_path/ install name is
// copied beside the executable. An extern var that no object or pulled
// member defines and that a library exports is E0001 at its declaration:
// only functions resolve to a library.
func (p *linkPlan) finishMacho(w *world, vars []externVar) []*diag.Diagnostic {
	if len(p.machos) == 0 {
		return nil
	}
	sysNames, d := w.libSystemNames()
	if d != nil {
		return []*diag.Diagnostic{d}
	}
	sys := map[string]bool{}
	for _, n := range sysNames {
		sys[n] = true
	}
	for _, n := range p.cand {
		if sys[n] {
			continue
		}
		for _, m := range p.machos {
			if m.funcs[n] || m.data[n] {
				m.used = true
				break
			}
		}
	}
	for _, m := range p.machos {
		if m.used && m.copy != "" {
			p.copies = append(p.copies, &dynLib{file: m.copy, copy: m.file})
		}
	}
	var ds []*diag.Diagnostic
	for _, v := range vars {
		if p.defs[v.name] || sys[v.name] {
			continue
		}
		for _, m := range p.machos {
			if m.funcs[v.name] || m.data[v.name] {
				lib := strings.Join(m.labels, ", ")
				ds = append(ds, diag.New(diag.E0001, v.span, fmt.Sprintf("extern var %s would resolve to %s (%s); only extern functions resolve to a library: declare it in C or read it through a function", v.name, m.install, lib)).
					Text("tool", "mk").Text("symbol", v.name).Text("library", lib))
				break
			}
		}
	}
	return ds
}

// machoInputs are the files of the libraries the link reads, in the
// graph's order: the frameworks and the libraries whose names are used.
func (p *linkPlan) machoInputs() []string {
	var out []string
	for _, m := range p.machos {
		if m.used {
			out = append(out, m.file)
		}
	}
	return out
}

// machoKeys are the macOS libraries' part of the link key: each one's
// install name and content, whether the link reads it and the name it is
// copied under.
func (p *linkPlan) machoKeys() []source.Hash {
	if len(p.machos) == 0 {
		return nil
	}
	h := source.NewHasher("mk.driver.macholibs.v1")
	for _, m := range p.machos {
		h.Hash(m.key)
		h.Bool(m.used)
		h.String(m.copy)
	}
	return []source.Hash{h.Sum()}
}

// libSystemNames is std's list of the names libSystem supplies.
func (w *world) libSystemNames() ([]string, *diag.Diagnostic) {
	raw, err := w.stdTree().readFile(libSystemList)
	if err != nil {
		return nil, diag.Toolchain("fs", "read std/"+libSystemList, err.Error(), "cannot read std/"+libSystemList)
	}
	names, err := toolchain.ParseDefList(string(raw))
	if err != nil {
		return nil, diag.Toolchain("ld64.lld", "", err.Error(), "std/"+libSystemList+" is not a name list")
	}
	return names, nil
}

// isMachO reports whether b starts with a Mach-O header's magic.
func isMachO(b []byte) bool {
	if len(b) < 4 {
		return false
	}
	m := binary.LittleEndian.Uint32(b)
	return m == macho.Magic64 || m == macho.Magic32
}

// machoMemberSymbols is memberSymbols for a Mach-O object: its external
// symbols as C names, a common symbol counting as defined.
func machoMemberSymbols(b []byte) (defined, undefined []string) {
	f, err := macho.NewFile(bytes.NewReader(b))
	if err != nil || f.Symtab == nil {
		return nil, nil
	}
	const nExt, nType, nUndf, nStab = 0x01, 0x0e, 0x00, 0xe0
	for _, s := range f.Symtab.Syms {
		if s.Type&nStab != 0 || s.Type&nExt == 0 {
			continue
		}
		n := cName(s.Name)
		if n == "" {
			continue
		}
		if s.Type&nType == nUndf && s.Value == 0 {
			undefined = append(undefined, n)
		} else {
			defined = append(defined, n)
		}
	}
	return defined, undefined
}

// Mach-O section types (the low byte of a section's flags) that an Mk
// program does not set up.
const (
	sModInitFuncPointers  = 0x09
	sModTermFuncPointers  = 0x0a
	sThreadLocalRegular   = 0x11
	sThreadLocalInitFuncs = 0x15
	sInitFuncOffsets      = 0x16
)

// machoMemberFault is memberFault for a Mach-O object: static
// constructors or destructors (__mod_init_func, __mod_term_func,
// __init_offsets), which dyld would run before the Mk runtime starts or
// never, and thread-local variables (__thread_vars and the sections of
// their data), which need libSystem's thread-local bootstrap.
func machoMemberFault(b []byte) (what, hint string) {
	f, err := macho.NewFile(bytes.NewReader(b))
	if err != nil {
		return "", ""
	}
	for _, s := range f.Sections {
		switch typ := s.Flags & 0xff; {
		case typ == sModInitFuncPointers || typ == sModTermFuncPointers || typ == sInitFuncOffsets:
			return "static constructors or destructors (" + s.Seg + "," + s.Name + ")",
				"dyld would run a constructor before the Mk runtime starts, and nothing runs a destructor: initialize the state from a function the program calls"
		case typ >= sThreadLocalRegular && typ <= sThreadLocalInitFuncs:
			return "thread-local storage (" + s.Seg + "," + s.Name + ")",
				"an Mk program sets up no thread-local storage for C: keep the state in memory the caller passes"
		}
	}
	return "", ""
}
