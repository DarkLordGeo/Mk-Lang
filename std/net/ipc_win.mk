// Why: Windows AF_UNIX does not support SCM_RIGHTS handle passing, so cross-
// process IPC on Windows duplicates handles into a peer PID over a kernel-
// authenticated named pipe or an explicit target process ID.
//
// What: WinCurrentPid, DuplicateHandle, WinPipeListener (ListenWinPipe,
// Accept, Close) and WinPipe (DialWinPipe, PeerPid, Read, WriteAll, SendHandles,
// RecvHandles, Close).
//
// How: wraps std.sys's Win32 named-pipe and DuplicateHandle primitives into
// cancel-safe IOCP-backed channels with zero unsafe code in std.net, matching
// Stream.SendHandles / Stream.RecvHandles framing semantics.

import std.core
import std.rt
import std.sys

const IpcFrameMagic: u32 = 0x4D4B_4850
const IpcMaxHandles: int = 64

PutU32LE(b: mut []u8, off: int, v: u32) {
    b[off] = Trunc[u8](v & 0xFF)
    b[off + 1] = Trunc[u8]((v >> 8) & 0xFF)
    b[off + 2] = Trunc[u8]((v >> 16) & 0xFF)
    b[off + 3] = Trunc[u8]((v >> 24) & 0xFF)
}

GetU32LE(b: []u8, off: int): u32 {
    return u32(b[off]) | (u32(b[off + 1]) << 8) | (u32(b[off + 2]) << 16) | (u32(b[off + 3]) << 24)
}

PutU64LE(b: mut []u8, off: int, v: u64) {
    PutU32LE(b, off, Trunc[u32](v & 0xFFFF_FFFF))
    PutU32LE(b, off + 4, Trunc[u32](v >> 32))
}

GetU64LE(b: []u8, off: int): u64 {
    return u64(GetU32LE(b, off)) | (u64(GetU32LE(b, off + 4)) << 32)
}

CheckSys(r: sys.OsResult): Error!i64 {
    return try Check(core.IoResult(value: r.value, err: r.err, os: r.os))
}

PipeReadExact(io: Io, h: uint, buf: mut []u8): Error!bool {
    var off := 0
    for off < buf.Len() {
        n := try CheckCount(core.IoRead(io, h, mut buf[off..], -1), buf.Len() - off)
        if n == 0 {
            if off == 0 {
                return false
            }
            fail Reset
        }
        off += n
    }
    return true
}

PipeWriteExact(io: Io, h: uint, data: []u8): Error!void {
    var off := 0
    for off < data.Len() {
        n := try CheckCount(core.IoWrite(io, h, data[off..], -1), data.Len() - off)
        if n == 0 {
            fail Reset
        }
        off += n
    }
}

/// Returns the current process's Windows process ID, or `Unsupported` outside
/// Windows. O(1); allocates nothing.
export WinCurrentPid(): Error!u32 {
    v := try CheckSys(sys.WinCurrentPid())
    return Trunc[u32](v)
}

/// Duplicates `handle` from the current process into process `target_pid` with
/// `DUPLICATE_SAME_ACCESS`, returning the raw handle value valid inside
/// `target_pid`. Fails with `Unsupported` outside Windows. O(1) system calls;
/// allocates nothing.
export DuplicateHandle(handle: uint, target_pid: u32): Error!uint {
    v := try CheckSys(sys.WinDuplicateHandle(handle, target_pid))
    return Trunc[uint](v)
}

/// A Windows named-pipe server listening at `\\.\pipe\<name>`. Linear: `Close`
/// releases it. `Send` but not `Share` so one task accepts connections at a time.
export linear struct WinPipeListener {
    next: uint
    name_len: int
    name: [260]u8
    nosh: [0]Cell[u8]
}

/// A connected Windows named-pipe IPC channel supporting IOCP-backed async byte
/// I/O, kernel-authenticated peer PID queries, and brokered `DuplicateHandle`
/// transfer (`SendHandles` / `RecvHandles`). Linear: `Close` releases it.
export linear struct WinPipe {
    h: uint
    peer_pid: u32
    rem_data: i64
    nosh: [0]Cell[u8]
}

/// Opens a Windows named-pipe server listening on `name` (`\\.\pipe\<name>`).
/// Fails with `Unsupported` off Windows or under a simulated `Io`,
/// `InvalidAddress` for a malformed pipe path, `AddrInUse` if another server
/// already holds that name, or `Canceled`.
export ListenWinPipe(io: Io, name: str): Error!WinPipeListener {
    try CancelPoint(io)
    if !core.IsNative(io) {
        fail Unsupported
    }
    nb := name.AsBytes()
    if nb.Len() <= 9 || nb.Len() > 259 {
        fail InvalidAddress
    }
    h := try CheckSys(sys.WinPipeListen(name))
    var buf: [260]u8 = [0; 260]
    (mut buf[0..nb.Len()]).CopyFrom(nb)
    return WinPipeListener(next: Trunc[uint](h), name_len: nb.Len(), name: buf, nosh: [])
}

/// Waits for and accepts one client connection on `self`, returning a connected
/// `WinPipe` with its kernel-verified `PeerPid`. Fails with `Canceled`,
/// `Unsupported`, or `Os`.
export WinPipeListener.Accept(mut self, io: Io): Error!WinPipe {
    try CancelPoint(io)
    if !core.IsNative(io) {
        fail Unsupported
    }
    pname := str.From(self.name[0..self.name_len]) else {
        fail InvalidAddress
    }
    var inst := self.next
    self.next = 0
    if inst == 0 {
        h := try CheckSys(sys.WinPipeNewInstance(pname))
        inst = Trunc[uint](h)
    }
    var ov: [4]u64 = [0; 4]
    beg := sys.WinPipeConnectBegin(inst, mut ov)
    if beg.err != core.SysErr.None {
        sys.WinCloseHandle(inst)
        _ = try CheckSys(beg)
    }
    if beg.value == 0 {
        ev := Trunc[uint](beg.os)
        ev_h := rt.NewHandle(ev, false)
        if ev_h == 0 {
            _ = sys.WinPipeConnectEnd(inst, mut ov, true)
            sys.WinCloseHandle(ev)
            sys.WinCloseHandle(inst)
            fail OutOfMemory
        }
        w := rt.ReadyHandle(io, ev_h, 0)
        done := sys.WinPipeConnectEnd(inst, mut ov, w.err != core.SysErr.None)
        _ = rt.CloseRuntimeHandle(ev_h)
        if w.err != core.SysErr.None {
            sys.WinCloseHandle(inst)
            _ = try Check(w)
        }
        if done.err != core.SysErr.None {
            sys.WinCloseHandle(inst)
            _ = try CheckSys(done)
        }
    }
    pid := sys.WinPipePeerPid(inst, true)
    if pid.err != core.SysErr.None {
        sys.WinCloseHandle(inst)
        _ = try CheckSys(pid)
    }
    nxt := sys.WinPipeNewInstance(pname)
    if nxt.err == core.SysErr.None {
        self.next = Trunc[uint](nxt.value)
    }
    rh := rt.NewPipeHandle(inst)
    if rh == 0 {
        sys.WinCloseHandle(inst)
        fail OutOfMemory
    }
    return WinPipe(h: rh, peer_pid: Trunc[u32](pid.value), rem_data: 0, nosh: [])
}

/// Closes the listening pipe and any standby instance. Never fails.
export WinPipeListener.Close(self) {
    WinPipeListener(next, name_len: _, name: _, nosh: _) := self
    if next != 0 {
        sys.WinCloseHandle(next)
    }
}

/// Connects to an existing Windows named pipe at `name` (`\\.\pipe\<name>`),
/// retrying `ERROR_PIPE_BUSY` until connected or canceled. Fails with
/// `Unsupported` off Windows or under a simulated `Io`, `Refused` if nothing is
/// listening, or `Canceled`.
export DialWinPipe(io: Io, name: str): Error!WinPipe {
    try CancelPoint(io)
    if !core.IsNative(io) {
        fail Unsupported
    }
    for {
        try CancelPoint(io)
        r := sys.WinPipeDialOnce(name)
        if r.err == core.SysErr.None {
            h := Trunc[uint](r.value)
            pid := sys.WinPipePeerPid(h, false)
            if pid.err != core.SysErr.None {
                sys.WinCloseHandle(h)
                _ = try CheckSys(pid)
            }
            rh := rt.NewPipeHandle(h)
            if rh == 0 {
                sys.WinCloseHandle(h)
                fail OutOfMemory
            }
            return WinPipe(h: rh, peer_pid: Trunc[u32](pid.value), rem_data: 0, nosh: [])
        }
        if r.err == core.SysErr.Other && r.os == 231 {
            io.Sleep(core.DurationOf(5_000_000)) else {
                fail Canceled
            }
            continue
        }
        _ = try CheckSys(r)
    }
}

/// Returns the kernel-authenticated process ID of the connected peer. O(1).
export WinPipe.PeerPid(&self): u32 {
    return self.peer_pid
}

/// Reads up to `buf.Len()` bytes from the pipe. Returns 0 on EOF.
export WinPipe.Read(mut self, io: Io, buf: mut []u8): Error!int {
    try CancelPoint(io)
    if buf.Len() == 0 {
        return 0
    }
    max := if self.rem_data > 0 && i64(buf.Len()) > self.rem_data {
        int(self.rem_data)
    } else {
        buf.Len()
    }
    n := try CheckCount(core.IoRead(io, self.h, mut buf[0..max], -1), max)
    if self.rem_data > 0 {
        self.rem_data -= i64(n)
    }
    return n
}

/// Writes every byte of `data` to the pipe.
export WinPipe.WriteAll(&self, io: Io, data: []u8): Error!void {
    try CancelPoint(io)
    try PipeWriteExact(io, self.h, data)
}

/// Duplicates `handles` (1 to 64 OS handles) into the peer process via
/// `DuplicateHandle` and sends them along with `data` in one framed message.
/// On duplication failure before sending, any handles already duplicated into
/// the peer are closed cleanly.
export WinPipe.SendHandles(&self, io: Io, data: []u8, handles: []uint): Error!void {
    if data.Len() == 0 || handles.Len() == 0 || handles.Len() > IpcMaxHandles {
        fail Os(code: 0)
    }
    try CancelPoint(io)
    if !core.IsNative(io) {
        fail Unsupported
    }
    var dups: [64]uint = [0; 64]
    var count := 0
    for i, h in handles {
        d := sys.WinDuplicateHandle(h, self.peer_pid)
        if d.err != core.SysErr.None {
            for j in 0..count {
                sys.WinCloseRemoteHandle(self.peer_pid, dups[j])
            }
            _ = try CheckSys(d)
        }
        dups[i] = Trunc[uint](d.value)
        count += 1
    }
    var frame: [528]u8 = [0; 528]
    PutU32LE(mut frame[..], 0, IpcFrameMagic)
    PutU32LE(mut frame[..], 4, Trunc[u32](count))
    PutU64LE(mut frame[..], 8, Trunc[u64](data.Len()))
    for i in 0..count {
        PutU64LE(mut frame[..], 16 + i * 8, u64(dups[i]))
    }
    PipeWriteExact(io, self.h, frame[0..16 + count * 8]) else err {
        for j in 0..count {
            sys.WinCloseRemoteHandle(self.peer_pid, dups[j])
        }
        fail err
    }
    try PipeWriteExact(io, self.h, data)
}

/// Receives a handle frame sent by `SendHandles`, pushing the duplicated local
/// handle values onto `into` and reading up to `buf.Len()` payload bytes into
/// `buf`. Returns 0 on EOF. Any unread payload bytes remain available to
/// subsequent `Read` or `RecvHandles` calls.
export WinPipe.RecvHandles(mut self, a: &Alloc, io: Io, buf: mut []u8, into: mut HeapList[uint]): Error!int {
    if buf.Len() == 0 {
        fail Os(code: 0)
    }
    try CancelPoint(io)
    if !core.IsNative(io) {
        fail Unsupported
    }
    if self.rem_data > 0 {
        return try self.Read(io, buf)
    }
    var hdr: [16]u8 = [0; 16]
    if !(try PipeReadExact(io, self.h, mut hdr[..])) {
        return 0
    }
    magic := GetU32LE(hdr[..], 0)
    count := int(GetU32LE(hdr[..], 4))
    data_len := Cast[i64](GetU64LE(hdr[..], 8))
    if magic != IpcFrameMagic || count <= 0 || count > IpcMaxHandles || data_len <= 0 {
        fail Reset
    }
    var raw_hs: [512]u8 = [0; 512]
    if !(try PipeReadExact(io, self.h, mut raw_hs[0..count * 8])) {
        fail Reset
    }
    for i in 0..count {
        h := Trunc[uint](GetU64LE(raw_hs[..], i * 8))
        into.Push(a, h) else {
            for j in i..count {
                sys.WinCloseHandle(Trunc[uint](GetU64LE(raw_hs[..], j * 8)))
            }
            fail OutOfMemory
        }
    }
    want := if i64(buf.Len()) > data_len { int(data_len) } else { buf.Len() }
    n := try CheckCount(core.IoRead(io, self.h, mut buf[0..want], -1), want)
    if n == 0 {
        fail Reset
    }
    self.rem_data = data_len - i64(n)
    return n
}

/// Closes the pipe handle. Never fails.
export WinPipe.Close(self) {
    WinPipe(h, peer_pid: _, rem_data: _, nosh: _) := self
    _ = rt.CloseRuntimeHandle(h)
}
