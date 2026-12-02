// Why: the task switch, task start, system-stack call and Linux entry
// points cannot be written in Mk or LLVM IR; each target needs them in its
// own assembly and calling convention.
//
// What: the aarch64 (AAPCS64) support routines as module assembly:
// arm64Switch (mk_switch), arm64TaskStart (mk_task_start), arm64CallSystem
// (mk_call_system), and on Linux arm64ELFStart (_start), arm64Clone
// (mk_clone) and arm64Sigreturn (mk_sigreturn); and arm64LibcEntryAsm,
// the system-libc entry.
//
// How: each is a Go string of assembly that support.go puts in the support
// pack; each routine brackets itself with .cfi_startproc and .cfi_endproc
// and states its CFA and saved-register rules, so .eh_frame (ELF) and
// compact unwind or __eh_frame (Mach-O) cover it. Each ends with brk #1
// under an undefined return address: the routines are packed with no
// padding, and an unwinder looks a return address up at address - 1, so
// for mk_task_start and mk_sigreturn, entered by a return, that last word
// of the routine before them must end the walk. aarch64 is assembled and
// inspected, not run.

package codegen

import (
	"strconv"
	"strings"
)

// arm64ELFStart passes the initial stack pointer to mk_start. The return
// address is undefined: _start is the outermost frame.
const arm64ELFStart = `
.cfi_startproc
.cfi_undefined x30
mov x29, #0
mov x0, sp
and sp, x0, #-16
bl mk_start
brk #1
.cfi_endproc
`

// arm64Switch is mk_switch(from: x0, to: x1): x19 to x30, d8 to d15
// and FPCR in a 176-byte frame; from[0] receives sp, to[0] gives the other's.
// The CFA is sp + 176 from the sub to the add on either stack, since the
// frame mk_switch loads has the layout it stored; each register's rule
// names its slot. After the add the entry rule (CFA = sp, every register
// in place) is back for the ret; the brk after it, never run, ends the walk
// for a return address of mk_task_start, which follows.
const arm64Switch = `
.cfi_startproc
.cfi_remember_state
sub sp, sp, #176
.cfi_def_cfa_offset 176
stp x19, x20, [sp, #0]
.cfi_offset x19, -176
.cfi_offset x20, -168
stp x21, x22, [sp, #16]
.cfi_offset x21, -160
.cfi_offset x22, -152
stp x23, x24, [sp, #32]
.cfi_offset x23, -144
.cfi_offset x24, -136
stp x25, x26, [sp, #48]
.cfi_offset x25, -128
.cfi_offset x26, -120
stp x27, x28, [sp, #64]
.cfi_offset x27, -112
.cfi_offset x28, -104
stp x29, x30, [sp, #80]
.cfi_offset x29, -96
.cfi_offset x30, -88
stp d8, d9, [sp, #96]
.cfi_offset d8, -80
.cfi_offset d9, -72
stp d10, d11, [sp, #112]
.cfi_offset d10, -64
.cfi_offset d11, -56
stp d12, d13, [sp, #128]
.cfi_offset d12, -48
.cfi_offset d13, -40
stp d14, d15, [sp, #144]
.cfi_offset d14, -32
.cfi_offset d15, -24
mrs x9, fpcr
str x9, [sp, #160]
mov x9, sp
str x9, [x0]
ldr x9, [x1]
mov sp, x9
ldr x9, [sp, #160]
msr fpcr, x9
ldp d14, d15, [sp, #144]
ldp d12, d13, [sp, #128]
ldp d10, d11, [sp, #112]
ldp d8, d9, [sp, #96]
ldp x29, x30, [sp, #80]
ldp x27, x28, [sp, #64]
ldp x25, x26, [sp, #48]
ldp x23, x24, [sp, #32]
ldp x21, x22, [sp, #16]
ldp x19, x20, [sp, #0]
add sp, sp, #176
.cfi_restore_state
ret
.cfi_undefined x30
brk #1
.cfi_endproc
`

// arm64TaskStart calls entry (x19) with its argument (x20); never returns.
// The return address is undefined: a task's first frame ends the walk.
const arm64TaskStart = `
.cfi_startproc
.cfi_undefined x30
mov x0, x20
blr x19
brk #1
.cfi_endproc
`

// arm64CallSystem is mk_call_system(fn: x0, args: x1, ss: x2). While fn
// runs on the system stack the CFA is x19 + 16, x19 holding the task
// stack's pointer after the pair of x19 and x30 is pushed. The brk after
// the ret is never run and ends the walk, as every routine's last word does.
const arm64CallSystem = `
.cfi_startproc
stp x19, x30, [sp, #-16]!
.cfi_def_cfa_offset 16
.cfi_offset x19, -16
.cfi_offset x30, -8
mov x19, sp
.cfi_def_cfa_register x19
mov x9, x0
mov x0, x1
ldr x10, [x2]
mov sp, x10
blr x9
mov sp, x19
.cfi_def_cfa_register sp
ldp x19, x30, [sp], #16
.cfi_def_cfa_offset 0
.cfi_restore x19
.cfi_restore x30
ret
.cfi_undefined x30
brk #1
.cfi_endproc
`

// arm64Clone is mk_clone(flags: x0, stack: x1, ptid: x2, ctid: x3, tls: x4,
// fn: x5, arg: x6). arm64's clone (220) takes tls in x3 and ctid in
// x4 (CONFIG_CLONE_BACKWARDS), so x3 and x4 are swapped through x9 before
// svc. The child pops fn and arg, clears the frame and link registers,
// calls fn(arg) and exits the thread (93); its path marks the return
// address undefined, the end of a walk, and the parent's path returns. The
// brk after the ret is never run and ends the walk for a return address of
// mk_sigreturn, which follows.
const arm64Clone = `
.cfi_startproc
sub x1, x1, #16
stp x5, x6, [x1]
mov x9, x3
mov x3, x4
mov x4, x9
mov x8, #220
svc #0
cbnz x0, 1f
.cfi_remember_state
.cfi_undefined x30
ldp x9, x0, [sp], #16
mov x29, #0
mov x30, #0
blr x9
mov x0, #0
mov x8, #93
svc #0
brk #1
1:
.cfi_restore_state
ret
.cfi_undefined x30
brk #1
.cfi_endproc
`

// arm64Sigreturn is the SA_RESTORER of rt_sigaction: rt_sigreturn (139).
// The return address is undefined, as on x86_64: the walk ends here.
const arm64Sigreturn = `
.cfi_startproc
.cfi_undefined x30
mov x8, #139
svc #0
brk #1
.cfi_endproc
`

// arm64LibcEntryAsm is LibcEntryAsm for aarch64-linux: mk_libc_start is
// glibc's aarch64 start.S (x0 is ld.so's rtld_fini, sp points at argc,
// then argv, envp and auxv): __libc_start_main(main: x0, argc: x1,
// argv: x2, init: x3, fini: x4, rtld_fini: x5, stack_end: x6), init and
// fini null (GLIBC_2.34), called through the GOT, with mk_libc_main as
// main. mk_libc_main(argc: w0, argv: x1) fills std's libc table through
// the GOT (each address the loader bound, -z now) and calls mk_start with
// argv - 8, the original stack pointer, where argc still lies, as the
// static entry passes it. Neither returns.
func arm64LibcEntryAsm() string {
	var b strings.Builder
	b.WriteString("\t.text\n\t.globl " + LibcEntry + "\n\t.type " + LibcEntry + ",@function\n\t.p2align 4\n" + LibcEntry + ":\n")
	for _, l := range strings.Split(strings.Trim(arm64LibcStart, "\n"), "\n") {
		b.WriteString("\t" + l + "\n")
	}
	b.WriteString("\t.size " + LibcEntry + ", .-" + LibcEntry + "\n")
	b.WriteString("\t.globl mk_libc_main\n\t.type mk_libc_main,@function\n\t.p2align 4\nmk_libc_main:\n")
	b.WriteString("\tmov x29, #0\n\tadrp x9, \"" + LibcTableSymbol + "\"\n\tadd x9, x9, :lo12:\"" + LibcTableSymbol + "\"\n")
	for i, n := range LibcSlotNames {
		b.WriteString("\tadrp x10, :got:" + n + "\n\tldr x10, [x10, :got_lo12:" + n + "]\n")
		b.WriteString("\tstr x10, [x9, #" + strconv.Itoa(8*i) + "]\n")
	}
	b.WriteString("\tsub x0, x1, #8\n\tbl " + symStart + "\n\tbrk #1\n")
	b.WriteString("\t.size mk_libc_main, .-mk_libc_main\n")
	libcWeakTable(&b)
	return b.String()
}

// arm64LibcStart is mk_libc_start's body: glibc's aarch64 start.S, with
// mk_libc_main as main.
const arm64LibcStart = `mov x29, #0
mov x30, #0
mov x5, x0
ldr x1, [sp]
add x2, sp, #8
mov x6, sp
mov x3, #0
mov x4, #0
adr x0, mk_libc_main
adrp x16, :got:__libc_start_main
ldr x16, [x16, :got_lo12:__libc_start_main]
blr x16
brk #1`
