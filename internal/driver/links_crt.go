// Why: a static C or C++ archive built for a hosted C runtime (HarfBuzz,
// ICU, ANGLE) holds constructors and thread-local storage that the C
// runtime's startup sets up. An Mk program links no C runtime, so such an
// archive is refused unless its link opts in with kind "static-crt", and
// then the link must do what the C runtime's startup would.
//
// What: the kind linkStaticCRT and its checks (crtKindFault, newPkgLink),
// coffMemberFault, which reads a COFF member's constructors, terminators and
// thread-local storage with or without the opt-in, and the startup object:
// crtStartAsm, linkPlan.addCRT, linkPlan.pulledFault, linkPlan.applyCRT and
// linkPlan.crtKeys.
//
// How: on x86_64-windows a "static-crt" link is a "static" link whose
// members may hold initializers (.CRT$XI*, .CRT$XC*), TLS callbacks
// (.CRT$XL*) and .tls data. The bin then links one more assembled object,
// the startup: it brackets the initializer tables with the first and last
// .CRT$X* sections lld-link sorts them between, defines the TLS directory
// _tls_used and its _tls_index, and enters through mk_crt_start, which runs
// the initializers and jumps to mk_start. Terminators (.CRT$XT*, .CRT$XP*)
// and dynamic TLS initializers (.CRT$XD*) stay E0001: nothing runs them.
// A graph with no such link links as before, with the same key.

package driver

import (
	"bytes"
	"context"
	"debug/pe"
	"encoding/binary"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"mk/internal/diag"
	"mk/internal/source"
	"mk/internal/toolchain"
	"mk/internal/types"
)

// linkStaticCRT is pkg.Link's kind for a static archive linked with the C
// runtime's startup: its constructors run before Main and its thread-local
// storage is set up for every thread. x86_64-windows only.
const linkStaticCRT = "static-crt"

// crtEntry is the entry of a bin that links a "static-crt" archive.
const crtEntry = "mk_crt_start"

// crtOptIn ends the hint of a COFF member's constructors or thread-local
// storage linked "static".
const crtOptIn = `, or link the archive with kind "static-crt", whose C runtime startup runs its constructors and sets up its thread-local storage`

// crtKindFault is the fault of a "static-crt" link's target: "" for
// x86_64-windows, and for a target that is not a link target at all, which
// the target check reports.
func crtKindFault(l Link) string {
	if l.Target == types.X86_64Windows.Name || !slices.Contains(linkTargets, l.Target) {
		return ""
	}
	return "link " + l.Name + `: kind "static-crt" (an archive linked with the C runtime's startup) is built for x86_64-windows only, not "` +
		l.Target + `"; link the archive "static" for this target, with no constructors or thread-local storage`
}

// newPkgLink is the link l of the package pkg at dir: a "static-crt" link
// is a "static" one with crt set, so every reader of the kind treats its
// archive as an archive.
func newPkgLink(l Link, pkg, dir string, man *Manifest) pkgLink {
	pl := pkgLink{Link: l, pkg: pkg, dir: dir, man: man}
	if l.Kind == linkStaticCRT {
		pl.Kind, pl.crt = linkStatic, true
	}
	return pl
}

// addCRT records the archive abs of the "static-crt" link l.
func (p *linkPlan) addCRT(abs string, l pkgLink) {
	if p.crt == nil {
		p.crt = map[string]bool{}
		p.crtLink = &l
	}
	p.crt[abs] = true
}

// pulledFault is memberFault for the pulled member m: a COFF member of a
// "static-crt" archive may hold what the startup sets up.
func (p *linkPlan) pulledFault(m pulledMember) (what, hint string) {
	if p.crt[m.archive] && !isMachO(m.data) && !bytes.HasPrefix(m.data, []byte("\x7fELF")) {
		return coffMemberFault(m.data, true)
	}
	return memberFault(m.data)
}

// coffMemberFault is memberFault for the COFF object b. Terminators and
// dynamic thread-local initializers are a fault in any archive;
// constructors and thread-local storage only in one not linked
// "static-crt" (crt false).
func coffMemberFault(b []byte, crt bool) (what, hint string) {
	const (
		ctorHint = "an Mk program runs no constructors or destructors: initialize the state from a function the program calls"
		tlsHint  = "an Mk program sets up no thread-local storage for C: keep the state in memory the caller passes"
		dtorHint = "an Mk program runs no terminators at exit, with the C runtime's startup or without: release the state from a function the program calls"
		dynHint  = "the C runtime's startup of an Mk program runs no dynamic thread-local initializers: give the thread-local variables constant initializers"
	)
	if len(b) >= 4 && binary.LittleEndian.Uint16(b) == 0 && binary.LittleEndian.Uint16(b[2:]) == 0xFFFF {
		return "", "" // a short import member, or an anonymous object
	}
	f, err := pe.NewFile(bytes.NewReader(b))
	if err != nil {
		return "", ""
	}
	for _, s := range f.Sections {
		n := s.Name
		switch {
		case hasAnyPrefix(n, ".CRT$XT", ".CRT$XP"):
			return "static destructors (" + n + ")", dtorHint
		case strings.HasPrefix(n, ".CRT$XD"):
			return "dynamic thread-local initializers (" + n + ")", dynHint
		case crt:
		case strings.HasPrefix(n, ".tls") || strings.HasPrefix(n, ".CRT$XL"):
			return "thread-local storage (" + n + ")", tlsHint + crtOptIn
		case strings.HasPrefix(n, ".CRT$X"):
			return "static constructors or destructors (" + n + ")", ctorHint + crtOptIn
		}
	}
	if crt {
		return "", ""
	}
	for _, s := range f.Symbols {
		if s.SectionNumber == 0 && (s.Name == "_tls_index" || s.Name == "_tls_used") {
			return "thread-local storage (" + s.Name + ")", tlsHint + crtOptIn
		}
	}
	return "", ""
}

// crtStartAsm is the startup object of a bin with a "static-crt" link, for
// x86_64-windows. lld-link sorts the sections of one name before '$' by
// the rest of their names, so the zero words in .CRT$XIA and .CRT$XIZ
// bracket every member's .CRT$XI* initializer (int (*)(void), non-zero on
// failure), .CRT$XCA and .CRT$XCZ its .CRT$XC* constructors (void
// (*)(void)), and .CRT$XLA and .CRT$XLZ its TLS callbacks; a zero slot in
// between is skipped. _tls_used is the TLS directory (lld-link points the
// image's at it): the raw data from .tls to .tls$ZZZ, the loader's
// _tls_index, and the callbacks, which the loader runs. mk_crt_start runs
// the initializers, then the constructors, on the entry's stack with the
// shadow space the x64 ABI gives a call, restores it and jumps to
// mk_start; an initializer that fails ends the process with
// __fastfail(FAST_FAIL_FATAL_APP_EXIT), as the C runtime's abort does.
const crtStartAsm = `	.section .CRT$XIA,"dr"
	.p2align 3
mk_crt_xi_a:
	.quad 0
	.section .CRT$XIZ,"dr"
	.p2align 3
mk_crt_xi_z:
	.quad 0
	.section .CRT$XCA,"dr"
	.p2align 3
mk_crt_xc_a:
	.quad 0
	.section .CRT$XCZ,"dr"
	.p2align 3
mk_crt_xc_z:
	.quad 0
	.section .CRT$XLA,"dr"
	.p2align 3
mk_crt_xl_a:
	.quad 0
	.section .CRT$XLZ,"dr"
	.p2align 3
mk_crt_xl_z:
	.quad 0
	.section .tls,"dw"
mk_crt_tls_start:
	.byte 0
	.section .tls$ZZZ,"dw"
mk_crt_tls_end:
	.byte 0
	.data
	.p2align 2
	.globl _tls_index
_tls_index:
	.long 0
	.section .rdata$T,"dr"
	.p2align 3
	.globl _tls_used
_tls_used:
	.quad mk_crt_tls_start
	.quad mk_crt_tls_end
	.quad _tls_index
	.quad mk_crt_xl_a+8
	.long 0
	.long 0
	.text
	.globl mk_crt_start
	.def mk_crt_start
	.scl 2
	.type 32
	.endef
	.p2align 4
mk_crt_start:
	.seh_proc mk_crt_start
	pushq %rbx
	.seh_pushreg %rbx
	pushq %rsi
	.seh_pushreg %rsi
	subq $40, %rsp
	.seh_stackalloc 40
	.seh_endprologue
	leaq mk_crt_xi_a(%rip), %rbx
	leaq mk_crt_xi_z(%rip), %rsi
1:
	cmpq %rsi, %rbx
	jae 3f
	movq (%rbx), %rax
	testq %rax, %rax
	je 2f
	callq *%rax
	testl %eax, %eax
	jne 9f
2:
	addq $8, %rbx
	jmp 1b
3:
	leaq mk_crt_xc_a(%rip), %rbx
	leaq mk_crt_xc_z(%rip), %rsi
4:
	cmpq %rsi, %rbx
	jae 6f
	movq (%rbx), %rax
	testq %rax, %rax
	je 5f
	callq *%rax
5:
	addq $8, %rbx
	jmp 4b
6:
	addq $40, %rsp
	popq %rsi
	popq %rbx
	jmp mk_start
9:
	movl $7, %ecx
	int $0x29
	ud2
	.seh_endproc
`

// applyCRT puts the startup object into the link job of a bin with a
// "static-crt" link: assembled into its own directory of work, linked after
// the objects, and the job's entry. A dynamic library bin is E0202 at the
// link: its entry is the loader's DllMain slot, not the program's, so
// nothing would run the constructors.
func (p *linkPlan) applyCRT(ctx context.Context, tools *toolchain.Tools, work string, job *toolchain.LinkJob) []*diag.Diagnostic {
	if p.crtLink == nil {
		return nil
	}
	if job.Kind == toolchain.Dynamic {
		return []*diag.Diagnostic{linkFail(*p.crtLink, ".kind", `link %s: kind "static-crt" runs the C runtime's startup from the program's entry, which a dynamic library bin does not have; link the archive "static" with no constructors or thread-local storage, or build the bin as an executable or a static library`, p.crtLink.Name)}
	}
	dir, err := os.MkdirTemp(work, "mkcrt-")
	if err != nil {
		return []*diag.Diagnostic{diag.Toolchain("fs", "mkdir in "+work, err.Error(), "cannot make the C runtime startup's directory")}
	}
	src, obj := filepath.Join(dir, "start.s"), filepath.Join(dir, "start.o")
	if err := os.WriteFile(src, []byte(crtStartAsm), 0o644); err != nil {
		return []*diag.Diagnostic{diag.Toolchain("fs", "write "+src, err.Error(), "cannot write "+src)}
	}
	if err := tools.CompileAsm(ctx, toolchain.CJob{Triple: p.triple, Input: src, Output: obj}); err != nil {
		return []*diag.Diagnostic{toolErrIn(err, "clang", "the C runtime startup did not assemble", work)}
	}
	job.Objects = append(append([]string(nil), job.Objects...), obj)
	job.Entry = crtEntry
	return nil
}

// crtKeys is the startup's text for the link key, nil with no
// "static-crt" link, so every other link keeps its key.
func (p *linkPlan) crtKeys() []source.Hash {
	if p.crtLink == nil {
		return nil
	}
	h := source.NewHasher("mk.driver.crtstart.v1")
	h.String(crtEntry)
	h.String(crtStartAsm)
	return []source.Hash{h.Sum()}
}
