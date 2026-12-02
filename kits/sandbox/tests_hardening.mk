// Why: a seccomp filter must hold for x32 system call numbers on x86_64, the
// compute preset must let the Mk runtime itself keep running, and a Windows
// handle owned by a WinJob or WinRestrictedToken must be closed exactly once.
//
// What: tests of the x32 guard, the runtime base allowlist, handle ownership
// and the Win32 error codes the plat layer reports.
//
// How: runs compiled programs through EvalSeccompBpf (tests_sandbox.mk) for
// both architectures, and live Job Object and token calls on Windows.

// X32Bit is the x86_64 kernel's __X32_SYSCALL_BIT.
const X32Bit: u32 = 0x40000000

NoArgs(): [6]u64 {
    var z: [6]u64 = [0; 6]
    return z
}

test "x86_64 filters kill x32 system call numbers before any rule" (sys: &System) {
    a := sys.arena
    args := NoArgs()
    // A deny list over an allowing default: x32 numbers must not slip past it.
    var deny := NewSeccompFilter(a, AuditArchX8664, SeccompRetAllow)
    deny.Kill(59).Must()         // execve
    deny.DenyErrno(41, 1).Must() // socket
    deny.AddArgRule(1, 0, ArgCmpOp.Eq, 2, 0, SeccompRetTrap).Must()
    deny_insns := deny.Build(a).Must()
    // An allowlist over a denying default.
    var allow := NewSeccompFilter(a, AuditArchX8664, RetErrno(1))
    allow.Allow(0).Must()
    allow.Allow(1).Must()
    allow_insns := allow.Build(a).Must()
    // No rules at all.
    empty := NewSeccompFilter(a, AuditArchX8664, SeccompRetAllow)
    empty_insns := empty.Build(a).Must()

    x32_nrs: [6]u32 = [X32Bit | 59, X32Bit | 41, X32Bit | 0, X32Bit | 1, X32Bit | 0x3FFFFFFF, 0xFFFFFFFF]
    for nr in x32_nrs {
        Assert(EvalSeccompBpf(deny_insns, AuditArchX8664, nr, args) == SeccompRetKillProcess)
        Assert(EvalSeccompBpf(allow_insns, AuditArchX8664, nr, args) == SeccompRetKillProcess)
        Assert(EvalSeccompBpf(empty_insns, AuditArchX8664, nr, args) == SeccompRetKillProcess)
    }
    // Native numbers keep their rules.
    Assert(EvalSeccompBpf(deny_insns, AuditArchX8664, 59, args) == SeccompRetKillProcess)
    Assert(EvalSeccompBpf(deny_insns, AuditArchX8664, 41, args) == RetErrno(1))
    Assert(EvalSeccompBpf(deny_insns, AuditArchX8664, 60, args) == SeccompRetAllow)
    Assert(EvalSeccompBpf(deny_insns, AuditArchX8664, X32Bit - 1, args) == SeccompRetAllow)
    var two := NoArgs()
    two[0] = 2
    Assert(EvalSeccompBpf(deny_insns, AuditArchX8664, 1, two) == SeccompRetTrap)
    Assert(EvalSeccompBpf(allow_insns, AuditArchX8664, 0, args) == SeccompRetAllow)
    Assert(EvalSeccompBpf(allow_insns, AuditArchX8664, 2, args) == RetErrno(1))
    Assert(EvalSeccompBpf(empty_insns, AuditArchX8664, 2, args) == SeccompRetAllow)

    // The guard is the program's fourth to sixth instruction, in kernel bytes.
    bytes := SerializeBpf(a, deny_insns).Must()
    want: [24]u8 = [
        0x20, 0x00, 0, 0, 0x00, 0x00, 0x00, 0x00, // ld [nr]
        0x35, 0x00, 0, 1, 0x00, 0x00, 0x00, 0x40, // jge #0x40000000, 0, 1
        0x06, 0x00, 0, 0, 0x00, 0x00, 0x00, 0x80, // ret KILL_PROCESS
    ]
    for i in 0..24 {
        Assert(bytes[24 + i] == want[i])
    }
}

test "aarch64 filters carry no x32 guard" (sys: &System) {
    a := sys.arena
    args := NoArgs()
    var f := NewSeccompFilter(a, AuditArchAarch64, SeccompRetAllow)
    f.Kill(221).Must() // execve
    insns := f.Build(a).Must()
    // arch check (3), ld nr, jeq, ret, default ret.
    Assert(insns.Len() == 7)
    Assert(EvalSeccompBpf(insns, AuditArchAarch64, 221, args) == SeccompRetKillProcess)
    Assert(EvalSeccompBpf(insns, AuditArchAarch64, X32Bit | 63, args) == SeccompRetAllow)
    Assert(EvalSeccompBpf(insns, AuditArchX8664, 63, args) == SeccompRetKillProcess)
}

// HostNr picks the x86_64 or the aarch64 number of a system call.
HostNr(x64: u32, a64: u32): u32 {
    return if HostAuditArch() == AuditArchAarch64 { a64 } else { x64 }
}

test "the compute preset allows what the Mk runtime calls and nothing that escapes" (sys: &System) {
    a := sys.arena
    f := MinimalComputeSeccomp(a, 1).Must()
    insns := f.Build(a).Must()
    arch := HostAuditArch()
    args := NoArgs()
    // The runtime's own calls: memory, threads, scheduling, time, signals, the epoll poller.
    allowed: [30]u32 = [
        HostNr(0, 63),    // read
        HostNr(1, 64),    // write
        HostNr(3, 57),    // close
        HostNr(9, 222),   // mmap
        HostNr(10, 226),  // mprotect
        HostNr(11, 215),  // munmap
        HostNr(12, 214),  // brk
        HostNr(28, 233),  // madvise
        HostNr(13, 134),  // rt_sigaction
        HostNr(14, 135),  // rt_sigprocmask
        HostNr(15, 139),  // rt_sigreturn
        HostNr(131, 132), // sigaltstack
        HostNr(24, 124),  // sched_yield
        HostNr(204, 123), // sched_getaffinity
        HostNr(35, 101),  // nanosleep
        HostNr(230, 115), // clock_nanosleep
        HostNr(228, 113), // clock_gettime
        HostNr(39, 172),  // getpid
        HostNr(186, 178), // gettid
        HostNr(234, 131), // tgkill
        HostNr(202, 98),  // futex
        HostNr(60, 93),   // exit
        HostNr(231, 94),  // exit_group
        HostNr(219, 128), // restart_syscall
        HostNr(233, 21),  // epoll_ctl
        HostNr(281, 22),  // epoll_pwait
        441,              // epoll_pwait2
        HostNr(271, 73),  // ppoll
        HostNr(318, 278), // getrandom
        HostNr(290, 19),  // eventfd2
    ]
    for nr in allowed {
        Assert(EvalSeccompBpf(insns, arch, nr, args) == SeccompRetAllow)
    }
    // A new thread (CLONE_THREAD, the runtime's carrier flags) is allowed; a new process is not.
    clone := HostNr(56, 220)
    var thread_args := NoArgs()
    thread_args[0] = 0x100 | 0x200 | 0x400 | 0x800 | 0x10000 | 0x40000 | 0x100000 | 0x200000
    Assert(EvalSeccompBpf(insns, arch, clone, thread_args) == SeccompRetAllow)
    var fork_args := NoArgs()
    fork_args[0] = 17 // SIGCHLD
    Assert(EvalSeccompBpf(insns, arch, clone, fork_args) == RetErrno(1))
    var vfork_args := NoArgs()
    vfork_args[0] = 0x100 | 0x4000 | 0x1000 | 17 // CLONE_VM | CLONE_VFORK | CLONE_PIDFD | SIGCHLD
    Assert(EvalSeccompBpf(insns, arch, clone, vfork_args) == RetErrno(1))

    denied: [12]u32 = [
        HostNr(59, 221),  // execve
        HostNr(257, 56),  // openat
        437,              // openat2
        HostNr(41, 198),  // socket
        HostNr(42, 203),  // connect
        HostNr(101, 117), // ptrace
        425,              // io_uring_setup
        426,              // io_uring_enter
        427,              // io_uring_register
        435,              // clone3
        HostNr(62, 129),  // kill
        HostNr(157, 167), // prctl
    ]
    for nr in denied {
        Assert(EvalSeccompBpf(insns, arch, nr, args) == RetErrno(1))
    }
}

IsOsFailedCode(err: Error, want: i64): bool {
    match err {
        OsFailed(code: c, op: _) { return c == want }
        _ { return false }
    }
}

test "a Job Object handle closed once is never closed again" (sys: &System) {
    a := sys.arena
    io := sys.io
    if Target.os != Os.Windows {
        return
    }
    lim := DefaultWorkerJobLimits()
    var j1 := CreateJob(a, io, "", lim).Must()
    Assert(j1.Close(io))
    // The handle table hands the freed slot to the next handle.
    var j2 := CreateJob(a, io, "", lim).Must()
    // A second Close of j1 must not reach j2's handle.
    Assert(!j1.Close(io))
    q := j2.QueryLimits(a, io).Must()
    Assert(q.active_process_limit == 1 && q.kill_on_job_close)
    Assert(j2.Close(io))
}

test "a restricted token handle closed once is never closed again" (sys: &System) {
    a := sys.arena
    io := sys.io
    if Target.os != Os.Windows {
        return
    }
    var t1 := CreateRestrictedToken(io, TokenDisableMaxPrivilege | TokenLua, IntegrityLow, false).Must()
    Assert(t1.Close(io))
    lim := DefaultWorkerJobLimits()
    var j := CreateJob(a, io, "", lim).Must()
    Assert(!t1.Close(io))
    _ = j.QueryLimits(a, io).Must()
    Assert(j.Close(io))
}

test "Win32 failures report the failing call's own error code" (sys: &System) {
    a := sys.arena
    io := sys.io
    if Target.os != Os.Windows {
        return
    }
    // A handle value that names no object: every call fails with ERROR_INVALID_HANDLE (6).
    bogus := WinJob(handle: 0x7FFF_FFF0)
    var assign_code := false
    _ = bogus.AssignCurrentProcess(io) else err {
        assign_code = IsOsFailedCode(err, 6)
    }
    Assert(assign_code)
    var query_code := false
    _ = bogus.QueryLimits(a, io) else err {
        query_code = IsOsFailedCode(err, 6)
    }
    Assert(query_code)
    var term_code := false
    _ = bogus.Terminate(io, 1) else err {
        term_code = IsOsFailedCode(err, 6)
    }
    Assert(term_code)
    // An unknown mitigation policy is ERROR_INVALID_PARAMETER (87).
    var pol_code := false
    _ = QueryMitigationPolicy(io, 999) else err {
        pol_code = IsOsFailedCode(err, 87)
    }
    Assert(pol_code)
}
