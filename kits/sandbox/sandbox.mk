// Why: expose convenient preset policy constructors combining seccomp-bpf,
// Landlock, and Windows mitigations for isolated browser/JS compute workers.
//
// What: MinimalComputeSeccomp and ApplyWorkerMitigations.
//
// How: builds conservative syscall/mitigation sets atop seccomp.mk and winpolicy.mk.

/// MinimalComputeSeccomp constructs a minimal seccomp-bpf allowlist for pure compute
/// workers supporting read/write/exit/futex/mmap/munmap/mprotect/brk on Target.arch.
export MinimalComputeSeccomp(a: &Arena, deny_errno: u16): Error!SeccompFilter from a {
    arch := HostAuditArch()
    var f := NewSeccompFilter(a, arch, RetErrno(deny_errno))
    if arch == AuditArchAarch64 {
        // AArch64 syscall numbers (<asm-generic/unistd.h>).
        try f.Allow(63)  // read
        try f.Allow(64)  // write
        try f.Allow(93)  // exit
        try f.Allow(94)  // exit_group
        try f.Allow(98)  // futex
        try f.Allow(214) // brk
        try f.Allow(215) // munmap
        try f.Allow(222) // mmap
        try f.Allow(226) // mprotect
        try f.Allow(278) // getrandom
    } else {
        // x86_64 syscall numbers (<asm/unistd_64.h>).
        try f.Allow(0)   // read
        try f.Allow(1)   // write
        try f.Allow(9)   // mmap
        try f.Allow(10)  // mprotect
        try f.Allow(11)  // munmap
        try f.Allow(12)  // brk
        try f.Allow(60)  // exit
        try f.Allow(202) // futex
        try f.Allow(231) // exit_group
        try f.Allow(318) // getrandom
    }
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
