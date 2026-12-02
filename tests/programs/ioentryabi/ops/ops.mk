// Why: an IoTable entry is collected only once some body reads its field,
// so the functions of a table no body reads an entry of stay out of the
// build unless something else brings them in.
// What: Table, an IoTable whose prockill entry is lib.Kill and whose other
// entries are the stubs below, and Probe, which takes a table and reads no
// entry of it.
// How: every stub answers Unsupported; no body of the program reads the
// prockill field of any table.
import lib
import std.runtime

export const Table: runtime.IoTable = runtime.IoTable(open: Open, read: Read, write: Write, size: Handle,
    sync: Handle, close: Handle, rename: Rename, remove: Path, listen: Path,
    accept: Handle, dial: Path, recv: Recv, send: SendData, now: Bare,
    sleep: Sleep, random: Random, yield: Bare, signal: Signal, wait: Wait,
    wake: Wake, mkdir: Path, stat: Stat, opendir: Path, readdir: ReadDir,
    udp: Udp, sendto: SendTo, recvfrom: RecvFrom, resolve: Resolve, spawn: Spawn,
    procwait: Handle, prockill: lib.Kill, inherited: Bare,
    enter: Hook, leave: Hook,
    deadline: Deadline, stdio: Stdio, call: Call)

// Probe answers 3 for any table; it reads none of t's entries.
export Probe(t: &runtime.IoTable): int {
    return 3
}

Unsupported(): runtime.IoResult {
    return runtime.IoResult(value: 0, err: runtime.SysErr.Unsupported, os: 0)
}

Open(io: Io, p: str, mode: u32): runtime.IoResult {
    return Unsupported()
}

Read(io: Io, h: uint, buf: mut []u8, pos: i64): runtime.IoResult {
    return Unsupported()
}

Write(io: Io, h: uint, data: []u8, pos: i64): runtime.IoResult {
    return Unsupported()
}

Handle(io: Io, h: uint): runtime.IoResult {
    return Unsupported()
}

Rename(io: Io, src: str, dst: str): runtime.IoResult {
    return Unsupported()
}

Path(io: Io, p: str): runtime.IoResult {
    return Unsupported()
}

Recv(io: Io, h: uint, buf: mut []u8): runtime.IoResult {
    return Unsupported()
}

SendData(io: Io, h: uint, data: []u8): runtime.IoResult {
    return Unsupported()
}

Bare(io: Io): runtime.IoResult {
    return Unsupported()
}

Sleep(io: Io, nanos: i64): runtime.IoResult {
    return Unsupported()
}

Random(io: Io, buf: mut []u8): runtime.IoResult {
    return Unsupported()
}

Signal(io: Io, s: u32): runtime.IoResult {
    return Unsupported()
}

Wait(io: Io, addr: *u32, expected: u32): runtime.IoResult {
    return Unsupported()
}

Wake(io: Io, addr: *u32, all: bool) {
}

Stat(io: Io, p: str, st: mut runtime.IoStat): runtime.IoResult {
    return Unsupported()
}

ReadDir(io: Io, h: uint, name: mut []u8, st: mut runtime.IoStat): runtime.IoResult {
    return Unsupported()
}

Udp(io: Io, addr: runtime.IoAddr): runtime.IoResult {
    return Unsupported()
}

SendTo(io: Io, h: uint, data: []u8, to: runtime.IoAddr): runtime.IoResult {
    return Unsupported()
}

RecvFrom(io: Io, h: uint, buf: mut []u8, from: mut runtime.IoAddr): runtime.IoResult {
    return Unsupported()
}

Resolve(io: Io, host: str, out: mut []runtime.IoAddr): runtime.IoResult {
    return Unsupported()
}

Spawn(io: Io, args: []str, child: mut runtime.IoChild): runtime.IoResult {
    return Unsupported()
}

Hook(io: Io, task: u64) {
}

Deadline(io: Io, rec: *u8, nanos: i64, op: u32): runtime.IoResult {
    return Unsupported()
}

Stdio(io: Io, i: u32, data: []u8): runtime.IoResult {
    return Unsupported()
}

Call(io: Io, a: *runtime.IoCallArgs): runtime.IoResult {
    return Unsupported()
}
