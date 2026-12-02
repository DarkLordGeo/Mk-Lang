// Why: a static C or C++ archive built for a hosted C runtime (HarfBuzz,
// ICU, ANGLE) holds constructors and thread-local storage that the C
// runtime's startup sets up. An Mk program links no C runtime, so such an
// archive is refused unless its link opts in with kind "static-crt", and
// then the link must do what the C runtime's startup would.
//
// What: the kind linkStaticCRT and its checks (crtKindFault, newPkgLink),
// coffMemberFault, which reads a COFF member's constructors, terminators and
// thread-local storage with or without the opt-in, crtBracketed, the
// checks the startup makes possible (linkPlan.crtFaults over crtNode,
// crtNodes and crtReach), and the startup object: crtStartAsm,
// linkPlan.addCRT, linkPlan.pulledFault, linkPlan.applyCRT and
// linkPlan.crtKeys.
//
// How: on x86_64-windows a "static-crt" link is a "static" link whose
// members may hold initializers (.CRT$XI*, .CRT$XC*), TLS callbacks
// (.CRT$XL*) and .tls data. The bin then links one more assembled object,
// the startup: it brackets the initializer tables with the first and last
// .CRT$X* sections lld-link sorts them between, defines the TLS directory
// _tls_used and its _tls_index, and enters through mk_crt_start, which runs
// the initializers and jumps to mk_start. Terminators (.CRT$XT*, .CRT$XP*),
// dynamic TLS initializers (.CRT$XD*) and a .CRT$X* section outside the
// brackets stay E0001: nothing runs them. So does startup code that reaches
// an export extern, which needs the Mk runtime, and an extern var bound to
// a thread-local variable. A graph with no such link adds nothing to its
// link or its link key.

package driver

import (
	"bytes"
	"context"
	"debug/pe"
	"encoding/binary"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"mk/internal/codegen"
	"mk/internal/diag"
	"mk/internal/mono"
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
		outHint  = "the C runtime's startup of an Mk program runs only the sections strictly between .CRT$XIA and .CRT$XIZ, .CRT$XCA and .CRT$XCZ, and .CRT$XLA and .CRT$XLZ: name a section between them, such as .CRT$XIU, .CRT$XCU or .CRT$XLB"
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
		case crt && strings.HasPrefix(n, ".CRT$X") && !crtBracketed(n):
			return "a C runtime startup section outside the startup's tables (" + n + ")", outHint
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

// crtBracketed reports whether lld-link sorts the section n between the
// startup's brackets: strictly between .CRT$XIA and .CRT$XIZ, .CRT$XCA and
// .CRT$XCZ, or .CRT$XLA and .CRT$XLZ, in byte order. A member's own
// .CRT$XIA or .CRT$XIZ is not: its place beside the startup's depends on
// the order of the link's inputs.
func crtBracketed(n string) bool {
	for _, t := range []string{".CRT$XI", ".CRT$XC", ".CRT$XL"} {
		if strings.HasPrefix(n, t) && n > t+"A" && n < t+"Z" {
			return true
		}
	}
	return false
}

// crtNode is one C input of a bin with a "static-crt" link, for
// crtFaults: a pulled archive member or a C object, with its defined and
// undefined names and, for a "static-crt" member or a C object, the first
// section of code the startup or the loader runs before the Mk runtime
// starts.
type crtNode struct {
	archive, member string // the archive's label and the member, or "" and the C object's file name
	defs, undefs    []string
	start           string
	tls             []string // the names it defines in .tls sections
}

// where names the node in a message.
func (n *crtNode) where() string {
	if n.archive == "" {
		return "C source object " + n.member
	}
	return "archive " + n.archive + ", member " + n.member
}

// crtNodes reads the pulled members and the C objects of a bin with a
// "static-crt" link.
func (p *linkPlan) crtNodes(cobjs []string, pulled []pulledMember) []*crtNode {
	var out []*crtNode
	add := func(n *crtNode, b []byte, crt bool) {
		n.defs, n.undefs = memberSymbols(b)
		if len(b) >= 4 && binary.LittleEndian.Uint16(b) == 0 && binary.LittleEndian.Uint16(b[2:]) == 0xFFFF {
			out = append(out, n)
			return
		}
		if f, err := pe.NewFile(bytes.NewReader(b)); err == nil {
			for _, s := range f.Sections {
				if crt && n.start == "" && crtBracketed(s.Name) {
					n.start = s.Name
				}
			}
			for _, s := range f.Symbols {
				if s.StorageClass == 2 /* IMAGE_SYM_CLASS_EXTERNAL */ && s.SectionNumber > 0 && int(s.SectionNumber) <= len(f.Sections) &&
					strings.HasPrefix(f.Sections[s.SectionNumber-1].Name, ".tls") {
					n.tls = append(n.tls, s.Name)
				}
			}
		}
		out = append(out, n)
	}
	for _, m := range pulled {
		add(&crtNode{archive: p.labels[m.archive], member: m.name}, m.data, p.crt[m.archive])
	}
	for _, o := range cobjs {
		if b, err := os.ReadFile(o); err == nil {
			add(&crtNode{member: filepath.Base(o)}, b, true) // the startup runs a C source's tables too
		}
	}
	return out
}

// crtFaults are the E0001s of a bin with a "static-crt" link that the
// startup makes possible: an extern var bound to a C thread-local variable,
// which would read the image's initial copy, not the calling thread's, at
// the var; and a member whose initializers, constructors or TLS callbacks
// reference an export extern of the program, through any chain of the C
// inputs' names, since that code runs before the Mk runtime starts and the
// export's entry onto a task needs the runtime. A static library bin
// (w.nativeObjects) takes only the first: the host's C runtime runs its
// members' startup code, and the library's runtime starts on its first
// call. insts are the bin's instances and globals its var globals.
func (p *linkPlan) crtFaults(w *world, insts *mono.Instances, globals []codegen.Global, cobjs []string, pulled []pulledMember) []*diag.Diagnostic {
	if p.crtLink == nil {
		return nil
	}
	nodes := p.crtNodes(cobjs, pulled)
	var ds []*diag.Diagnostic
	tls := map[string]*crtNode{}
	defBy := map[string]*crtNode{}
	for _, n := range nodes {
		for _, s := range n.tls {
			tls[s] = n
		}
		for _, s := range n.defs {
			if defBy[s] == nil {
				defBy[s] = n
			}
		}
	}
	for _, v := range w.externVars(globals) {
		if n := tls[v.name]; n != nil {
			ds = append(ds, diag.New(diag.E0001, v.span, fmt.Sprintf(
				"extern var %s is a thread-local variable of %s: an extern var would read the image's initial copy, not the calling thread's; read and write it through a C function",
				v.name, n.where())).Text("tool", "mk").Text("symbol", v.name))
		}
	}
	if w.nativeObjects {
		return ds
	}
	exports := map[string]bool{}
	for i := range insts.List {
		it := w.items.Get(insts.List[i].Item)
		fd, ok := it.Decl.(*types.FuncDecl)
		path := w.items.Module(it.Module).Path
		if ok && fd.Sig.Extern && it.Exported && insts.List[i].Body != nil && path != "std" && !strings.HasPrefix(path, "std.") {
			exports[insts.List[i].Symbol] = true
		}
	}
	for _, n := range nodes {
		if n.start == "" {
			continue
		}
		sym, via := crtReach(n, defBy, exports)
		if sym == "" {
			continue
		}
		through := ""
		if via != n {
			through = " through " + via.where()
		}
		d := diag.New(diag.E0001, source.Span{}, fmt.Sprintf(
			"%s, has startup code (%s), which runs before the Mk runtime starts, and it references the export extern %s%s; an export extern called before the runtime starts ends the program: call it once Main has started, from a function Main calls",
			n.where(), n.start, sym, through)).Text("tool", "mk")
		if n.archive != "" {
			d = d.Text("archive", n.archive)
		}
		ds = append(ds, d.Text("member", n.member).Text("symbol", sym))
	}
	return ds
}

// crtReach finds an export extern the node from reaches through the C
// inputs' names (defBy, each name's first definer): the export and the
// node that references it, or "" and nil.
func crtReach(from *crtNode, defBy map[string]*crtNode, exports map[string]bool) (string, *crtNode) {
	seen := map[*crtNode]bool{from: true}
	for queue := []*crtNode{from}; len(queue) > 0; queue = queue[1:] {
		n := queue[0]
		for _, u := range n.undefs {
			if exports[u] {
				return u, n
			}
			if d := defBy[u]; d != nil && !seen[d] {
				seen[d] = true
				queue = append(queue, d)
			}
		}
	}
	return "", nil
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
