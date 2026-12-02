// Why: expose convenient preset policy constructors combining seccomp-bpf,
// Landlock, and Windows mitigations for isolated browser/JS compute workers.
//
// What: AllowRuntimeBase, MinimalComputeSeccomp and\n// ApplyHardenedImageAndExtensionMitigations.
//
// How: builds conservative syscall/mitigation sets atop seccomp.mk and winpolicy.mk.

// CloneThreadFlag is CLONE_THREAD: the clone makes a thread of this process.
const CloneThreadFlag: u64 = 0x10000

// RuntimeBaseX64 and RuntimeBaseA64 are the calls the Mk runtime makes after start-up
// on the epoll poller (<asm/unistd_64.h>, <asm-generic/unistd.h>), in the same order:
// read write close mmap mprotect munmap brk madvise rt_sigaction rt_sigprocmask
// rt_sigreturn sigaltstack sched_yield sched_getaffinity nanosleep clock_nanosleep
// clock_gettime getpid gettid tgkill futex exit exit_group restart_syscall epoll_ctl
// epoll_pwait epoll_pwait2 ppoll eventfd2 getrandom.
const RuntimeBaseX64: [30]u32 = [
    0, 1, 3, 9, 10, 11, 12, 28, 13, 14,
    15, 131, 24, 204, 35, 230, 228, 39, 186, 234,
    202, 60, 231, 219, 233, 281, 441, 271, 290, 318,
]
const RuntimeBaseA64: [30]u32 = [
    63, 64, 57, 222, 226, 215, 214, 233, 134, 135,
    139, 132, 124, 123, 101, 115, 113, 172, 178, 131,
    98, 93, 94, 128, 21, 22, 441, 73, 19, 278,
]

/// AllowRuntimeBase allows what the Mk runtime itself calls once started, so a
/// filter with a denying default does not break the program: memory, threads
/// (clone only with CLONE_THREAD), scheduling, time, signals and their return,
/// and the epoll poller's waits. The process must run with MK_IO=epoll:
/// io_uring_setup, io_uring_enter and io_uring_register stay denied, since the
/// operations a ring runs never pass through seccomp. execve, new processes,
/// openat, sockets, kill, ptrace and prctl are not in the base.
export SeccompFilter.AllowRuntimeBase(mut self): Error!void {
    var clone_nr: u32 = 56
    if self.audit_arch == AuditArchAarch64 {
        clone_nr = 220
        for nr in RuntimeBaseA64 {
            try self.Allow(nr)
        }
    } else if self.audit_arch == AuditArchX8664 {
        for nr in RuntimeBaseX64 {
            try self.Allow(nr)
        }
    } else {
        fail InvalidRule(reason: "unsupported seccomp audit architecture")
    }
    try self.AddArgRule(clone_nr, 0, ArgCmpOp.MaskedEq, CloneThreadFlag, CloneThreadFlag, SeccompRetAllow)
}

/// MinimalComputeSeccomp constructs a seccomp-bpf allowlist for pure compute workers
/// on Target.arch: AllowRuntimeBase and nothing else, every other call failing with
/// deny_errno. Install it with InstallSeccomp in a process started with MK_IO=epoll.
export MinimalComputeSeccomp(a: &Arena, deny_errno: u16): Error!SeccompFilter from a {
    var f := NewSeccompFilter(a, HostAuditArch(), RetErrno(deny_errno))
    try f.AllowRuntimeBase()
    return f
}
/// ApplyHardenedImageAndExtensionMitigations locks down extension points and
/// remote/low-integrity image loading on Windows (fails UnsupportedTarget elsewhere).
export ApplyHardenedImageAndExtensionMitigations(io: Io): Error!void {
    if Target.os != Os.Windows {
        fail UnsupportedTarget
    }
    try ApplyMitigationPolicy(io, PolicyExtensionPointDisable, ExtensionPointDisable)
    try ApplyMitigationPolicy(io, PolicyImageLoad, ImageLoadNoRemote | ImageLoadNoLowLabel)
}
