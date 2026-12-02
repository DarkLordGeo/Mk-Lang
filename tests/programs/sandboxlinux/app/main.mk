// Why: seccomp and Landlock act per thread unless asked otherwise, and an Mk
// process runs on several carrier threads, so the kit's guarantees hold only
// when checked on a real kernel with real threads.
//
// What: a parent that runs this program twice with MK_IO=epoll, and the two
// child modes: "threads" (a thread started before a filter is filtered too;
// the compute preset keeps tasks, timers and output working and denies
// openat, new processes, clone3 (ENOSYS) and tgkill to another process,
// and allows tgkill to its own threads; Landlock refuses a process with several
// threads) and "one" (Landlock is not refused on the only thread).
//
// How: getppid, which the runtime never calls, is denied with EOPNOTSUPP
// (95) by a filter installed while a runtime.Thread waits; that thread then
// calls it. Expected output: sandboxlinux.out.
import sandbox
import std.atomic
import std.fs
import std.linux
import std.proc
import std.runtime
import std.time

const Eopnotsupp: u16 = 95

var Ready: atomic.Atomic[i64] = atomic.Atomic[i64].New(0)
var Go: atomic.Atomic[i64] = atomic.Atomic[i64].New(0)
var OtherErrno: atomic.Atomic[i64] = atomic.Atomic[i64].New(-1)
var Sum: atomic.Atomic[i64] = atomic.Atomic[i64].New(0)

GetppidNr(): u32 {
    return if Target.arch == Arch.Arm64 { 173 } else { 110 }
}

// GetppidErrno is getppid(2)'s errno on the calling thread: 0 when allowed.
GetppidErrno(): i64 {
    unsafe "getppid takes no argument and touches no memory" {
        v := linux.Syscall(Cast[uint](GetppidNr()), 0, 0, 0, 0, 0, 0)
        return i64(v.errno)
    }
}

// RawErrno is the errno of system call nr with arguments a0..a2 (0 when it
// succeeds); every call here passes only numbers.
RawErrno(nr: u32, a0: u64, a1: u64, a2: u64): i64 {
    unsafe "tgkill, getpid, gettid and clone3 with a null argument touch no memory of this program" {
        v := linux.Syscall(Cast[uint](nr), Cast[uint](a0), Cast[uint](a1), Cast[uint](a2), 0, 0, 0)
        return i64(v.errno)
    }
}

// RawValue is system call nr's result with no arguments (getpid, gettid).
RawValue(nr: u32): u64 {
    unsafe "getpid and gettid take no argument and touch no memory" {
        v := linux.Syscall(Cast[uint](nr), 0, 0, 0, 0, 0, 0)
        return Cast[u64](v.r)
    }
}

// SignalLines reports, under the compute preset, tgkill with signal 0 to
// this process's own thread (allowed), to a thread group id above the
// kernel's pid limit (the filter's EPERM, where the kernel would say ESRCH),
// and clone3 with no arguments (ENOSYS, where the kernel would say EINVAL).
SignalLines(): (own: i64, other: i64, clone3: i64) {
    arm := Target.arch == Arch.Arm64
    tgkill: u32 = if arm { 131 } else { 234 }
    pid := RawValue(if arm { 172 } else { 39 })
    tid := RawValue(if arm { 178 } else { 186 })
    return (
        own: RawErrno(tgkill, pid, tid, 0),
        other: RawErrno(tgkill, 0x3FFFFFF0, 0x3FFFFFF0, 0),
        clone3: RawErrno(435, 0, 0, 0),
    )
}

// Waiter runs on a thread of its own, started before the filter, and calls
// getppid once the filter is in.
Waiter(io: Io) {
    _ = Ready.Swap(1, atomic.SeqCst)
    for Go.Load(atomic.SeqCst) == 0 {
        io.Sleep(time.Millis(1)) else { return }
    }
    _ = OtherErrno.Swap(GetppidErrno(), atomic.SeqCst)
}

JoinAll(j: runtime.Joined, io: Io) {
    j.Join(io) else {
        JoinAll(j, io.NoCancel())
    }
}

AddTo(i: int) {
    _ = Sum.FetchAdd(i64(i), atomic.SeqCst)
}

IsThreadRefusal(err: sandbox.Error): bool {
    match err {
        sandbox.InvalidRule(reason: _) { return true }
        _ { return false }
    }
}

LandlockLine(a: &Arena): str {
    var rs := sandbox.NewLandlockRuleset(a, sandbox.LandlockFsReadOnly, 0)
    rs.AllowPath("/", sandbox.LandlockFsReadOnly) else { return "ruleset failed" }
    sandbox.ApplyLandlock(a, &rs) else err {
        if IsThreadRefusal(err) {
            return "refused for threads"
        }
        return "not refused for threads"
    }
    return "not refused for threads"
}

// InstallGetppidFilter installs a filter that allows everything but getppid.
InstallGetppidFilter(a: &Arena): bool {
    var f := sandbox.NewSeccompFilter(a, sandbox.HostAuditArch(), sandbox.SeccompRetAllow)
    f.DenyErrno(GetppidNr(), Eopnotsupp) else { return false }
    sandbox.InstallSeccomp(a, &f) else { return false }
    return true
}

Threads(sys: &System): WriteError|OutOfMemory!int {
    a := sys.arena
    io := sys.io
    var out := sys.Stdout()
    j := runtime.Thread(io, Waiter)
    for Ready.Load(atomic.SeqCst) == 0 {
        io.Sleep(time.Millis(1)) else { break }
    }
    landlock := LandlockLine(a)
    installed := InstallGetppidFilter(a)
    here := GetppidErrno()
    _ = Go.Swap(1, atomic.SeqCst)
    JoinAll(j, io)
    try Print(mut out, "landlock with other threads running: {l}\n", (l: landlock))
    if !installed {
        try Print(mut out, "install failed\n")
        try out.Flush()
        return 3
    }
    try Print(mut out, "filter on this thread: getppid errno {e}\n", (e: here))
    try Print(mut out, "filter on a thread started before it: getppid errno {e}\n", (e: OtherErrno.Load(atomic.SeqCst)))
    try out.Flush()

    preset := sandbox.MinimalComputeSeccomp(a, 1) else { return 4 }
    sandbox.InstallSeccomp(a, &preset) else e {
        try Print(mut out, "preset install failed: {e}\n", (e))
        try out.Flush()
        return 5
    }
    scope s := io.Scope() {
        for i in 1..101 {
            s.go AddTo(i)
        }
    }
    try Print(mut out, "compute preset: tasks summed {n}\n", (n: Sum.Load(atomic.SeqCst)))
    io.Sleep(time.Millis(2)) else { return 6 }
    try Print(mut out, "compute preset: timer slept\n")
    try out.Flush()
    try Print(mut out, "compute preset: openat {v}\n", (v: if CanRead(a, io) { "allowed" } else { "denied" }))
    try Print(mut out, "compute preset: new process {v}\n", (v: if CanSpawn(a, io, sys.args[0]) { "allowed" } else { "denied" }))
    sig := SignalLines()
    try Print(mut out, "compute preset: tgkill this process errno {e}\n", (e: sig.own))
    try Print(mut out, "compute preset: tgkill another process errno {e}\n", (e: sig.other))
    try Print(mut out, "compute preset: clone3 errno {e}\n", (e: sig.clone3))
    try out.Flush()
    return 0
}

CanRead(a: &Arena, io: Io): bool {
    _ = fs.ReadBytes(a, io, "/proc/self/stat") else { return false }
    return true
}

CanSpawn(a: &Arena, io: Io, self_exe: str): bool {
    args: [2]str = [self_exe, "noop"]
    _ = proc.Run(a, io, args[..], b"", 4096) else { return false }
    return true
}

One(sys: &System): WriteError|OutOfMemory!int {
    var out := sys.Stdout()
    try Print(mut out, "landlock on the only thread: {l}\n", (l: LandlockLine(sys.arena)))
    try out.Flush()
    return 0
}

RunChild(sys: &System, mode: str, env: []str): WriteError|OutOfMemory!int {
    var out := sys.Stdout()
    var c := proc.DefaultCommand
    args: [2]str = [sys.args[0], mode]
    c.args = args[..]
    c.env = proc.Env.Extend(vars: env)
    c.stdin = proc.Stdio.Null
    c.stdout = proc.Stdio.Inherit
    c.stderr = proc.Stdio.Inherit
    r := proc.Spawn(sys.arena, sys.io, &c) else e {
        try Print(mut out, "spawn failed: {e}\n", (e))
        try out.Flush()
        return 20
    }
    (child, stdin, stdout, stderr) := r
    if w := stdin {
        w.Close()
    }
    if p := stdout {
        p.Close()
    }
    if p := stderr {
        p.Close()
    }
    st := child.Wait(sys.io) else e {
        child.Detach()
        try Print(mut out, "wait failed: {e}\n", (e))
        try out.Flush()
        return 21
    }
    code := st.code else { return 22 }
    try Print(mut out, "child exit {c}\n", (c: code))
    try out.Flush()
    return code
}

export Main(sys: &System): WriteError|OutOfMemory!int {
    if sys.args.Len() >= 2 {
        mode := sys.args[1]
        if mode == "threads" {
            return try Threads(sys)
        }
        if mode == "one" {
            return try One(sys)
        }
        return 0 // "noop"
    }
    env_threads: [1]str = ["MK_IO=epoll"]
    if try RunChild(sys, "threads", env_threads[..]) != 0 {
        return 1
    }
    env_one: [2]str = ["MK_IO=epoll", "MK_CARRIERS=1"]
    if try RunChild(sys, "one", env_one[..]) != 0 {
        return 1
    }
    return 0
}
