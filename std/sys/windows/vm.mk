// Why: std.vm lets a program change page protections and generate machine
// code at run time, and on Windows that must hold to W^X: no page is ever
// writable and executable at once.
//
// What: VmProtect, VmCode with VmCodeNew, VmCodeCommit, VmCodePerPage,
// VmCodeBeginWrite, VmCodeEndWrite, VmCodeProtect and VmCodeFree, and VmFlush.
//
// How: protection changes on committed pages (VirtualProtect), a code
// region's two views of one pagefile-backed section (the writable view kept
// PAGE_READWRITE and never executable, the executable view PAGE_EXECUTE_READ
// and never writable throughout, so Edit/EditRange/Done need zero protection
// system calls), and the instruction-cache flush (FlushInstructionCache).
// Each returns GetLastError's code or 0, so the caller can make vm.Error.Os.

import std.raw

const VmPageReadOnly: u32 = 0x02
const VmPageExecuteReadWrite: u32 = 0x40
const VmFileMapWrite: u32 = 0x0002
const VmFileMapRead: u32 = 0x0004
const VmFileMapExecute: u32 = 0x0020
// SEC_RESERVE: a section whose pages are reserved, each committed later by
// VirtualAlloc(MEM_COMMIT) through a view (VmCodeCommit).
const VmSecReserve: u32 = 0x0400_0000
// INVALID_HANDLE_VALUE: a section backed by the paging file.
const VmPagefile: uint = 0xFFFF_FFFF_FFFF_FFFF

/// VmProtect sets the protection of the committed pages [p, p + size):
/// prot 0 none, 1 read, 2 read-write (never executable: std.vm's Prot has no
/// such value). 0, or GetLastError's code (ERROR_INVALID_ADDRESS, 487, for
/// pages that are reserved but not committed).
/// O(1): one system call; allocates nothing.
export VmProtect(p: *u8, size: int, prot: u32): i64 {
    pr: u32 = if prot == 2 { PageReadWrite } else if prot == 1 { VmPageReadOnly } else { PageNoAccess }
    var old: u32 = 0
    unsafe "kernel32; [p, p + size) lies in a reservation the caller owns, and old is a local" {
        if VirtualProtect(p, Trunc[uint](size), pr, raw.OfMut(mut old)) == 0 {
            return i64(GetLastError())
        }
        return 0
    }
}

/// VmCode is a code region's two views of one section: w the writable view
/// (read-write on committed pages, never executable), x read-execute (never
/// writable), each size bytes; err GetLastError's code when it could not be
/// made (then both are null).
export struct VmCode {
    export w: *u8
    export x: *u8
    export err: i64
}

/// VmCodeNew makes a code region of size bytes: a pagefile-backed section
/// created PAGE_EXECUTE_READWRITE (the most any view may take), committed
/// whole (commit) or SEC_RESERVE (not commit: every page reserved until
/// VmCodeCommit), mapped once FILE_MAP_WRITE and once FILE_MAP_READ |
/// FILE_MAP_EXECUTE; the section handle is closed, the views keep it. Because
/// w is never executable and x is never writable, W^X holds without calling
/// VirtualProtect on Edit or Done. On any failure what was made is undone
/// and err holds the code.
/// O(1): three system calls (four on failure); commits nothing until written.
export VmCodeNew(size: int, commit: bool): VmCode {
    u := Trunc[u64](size)
    prot: u32 = if commit { VmPageExecuteReadWrite } else { VmPageExecuteReadWrite | VmSecReserve }
    unsafe "kernel32 on a handle this function owns and closes; the views are new and the caller's" {
        h := CreateFileMappingW(VmPagefile, raw.Null[u8](), prot, Trunc[u32](u >> 32), Trunc[u32](u), raw.Null[u16]())
        if h == 0 {
            return VmCode(w: raw.Null[u8](), x: raw.Null[u8](), err: i64(GetLastError()))
        }
        w := MapViewOfFile(h, VmFileMapWrite, 0, 0, Trunc[uint](size))
        if raw.IsNull(w) {
            e := i64(GetLastError())
            _ = CloseHandle(h)
            return VmCode(w: raw.Null[u8](), x: raw.Null[u8](), err: e)
        }
        x := MapViewOfFile(h, VmFileMapRead | VmFileMapExecute, 0, 0, Trunc[uint](size))
        e := i64(GetLastError())
        _ = CloseHandle(h)
        if raw.IsNull(x) {
            _ = UnmapViewOfFile(w)
            return VmCode(w: raw.Null[u8](), x: raw.Null[u8](), err: e)
        }
        return VmCode(w: w, x: x, err: 0)
    }
}

/// VmCodeCommit commits [offset, offset + size) of a region VmCodeNew made
/// with commit false, page-aligned and inside it: VirtualAlloc(MEM_COMMIT)
/// through the writable view with PAGE_READWRITE, which commits the
/// section's pages so the executable view sees them PAGE_EXECUTE_READ. 0, or
/// GetLastError's code.
/// O(1): one system call; commits size bytes.
export VmCodeCommit(c: &VmCode, offset: int, size: int): i64 {
    unsafe "kernel32; [w + offset, w + offset + size) lies in the caller's writable view" {
        if raw.IsNull(VirtualAlloc(raw.FromAddr[u8](raw.Addr(c.w) + Trunc[uint](offset)), Trunc[uint](size), MemCommit, PageReadWrite)) {
            return i64(GetLastError())
        }
        return 0
    }
}

/// VmCodePerPage is false on Windows: the separate writable view stays
/// PAGE_READWRITE and never executable while the executable view stays
/// PAGE_EXECUTE_READ, so Edit, EditRange and Done need no VirtualProtect calls.
/// O(1); allocates nothing.
export VmCodePerPage(c: &VmCode): bool {
    return false
}

/// VmCodeBeginWrite is a no-op on Windows (VmCodeProtect unseals committed
/// pages of the writable view). O(1); allocates nothing.
export VmCodeBeginWrite(c: &VmCode): i64 {
    return 0
}

/// VmCodeEndWrite is a no-op on Windows (VmCodeProtect seals committed pages
/// of the writable view). O(1); allocates nothing.
export VmCodeEndWrite(c: &VmCode) {
}

/// VmCodeProtect sets the writable view's committed pages [offset, offset +
/// size) to PAGE_READWRITE (writable) or PAGE_READONLY (sealed); the
/// executable view is untouched. 0, or GetLastError's code.
/// O(1): one system call; allocates nothing.
export VmCodeProtect(c: &VmCode, offset: int, size: int, writable: bool): i64 {
    pr: u32 = if writable { PageReadWrite } else { VmPageReadOnly }
    var old: u32 = 0
    unsafe "kernel32; [w + offset, w + offset + size) lies in the caller's writable view" {
        p := raw.FromAddr[u8](raw.Addr(c.w) + Trunc[uint](offset))
        if VirtualProtect(p, Trunc[uint](size), pr, raw.OfMut(mut old)) == 0 {
            return i64(GetLastError())
        }
        return 0
    }
}

/// VmCodeFree unmaps both views VmCodeNew made.
/// O(1): two system calls; gives back the region. Allocates nothing.
export VmCodeFree(c: &VmCode, size: int) {
    unsafe "kernel32; both views are the caller's and no longer used" {
        _ = UnmapViewOfFile(c.w)
        _ = UnmapViewOfFile(c.x)
    }
}

/// VmFlush makes code written through a region's writable view visible to
/// execution at [x, x + n): FlushInstructionCache, which Windows documents
/// as required after writing code, though x86_64 keeps the caches coherent.
/// O(1): one system call; allocates nothing.
export VmFlush(x: *u8, n: int) {
    unsafe "kernel32; [x, x + n) is a view the caller owns" {
        _ = FlushInstructionCache(GetCurrentProcess(), x, Trunc[uint](n))
    }
}

const WinUnwPage: int = 4096
const WinUnwSlots: int = 127

struct WinUnwEntry {
    base: u64
    table: u64
}

struct WinUnwChunk {
    next: uint
    pad: uint
    entries: [127]WinUnwEntry
}

struct WinUnwState {
    mu: raw.Atomic[u32]
    head: raw.Atomic[uint]
    unreg: raw.Atomic[u64]
}

var WinUnw: WinUnwState = WinUnwState(mu: raw.Atomic[u32].New(0), head: raw.Atomic[uint].New(0), unreg: raw.Atomic[u64].New(0))

WinUnwLock() {
    for !WinUnw.mu.Cas(0, 1) {
        unsafe "kernel32 yield while contended" {
            _ = SwitchToThread()
        }
    }
}

WinUnwUnlock() {
    WinUnw.mu.StoreOrd(0, 2)
}

WinUnwUnregAll(x_base: uint) {
    WinUnwLock()
    defer WinUnwUnlock()
    var cur := WinUnw.head.Load()
    for cur != 0 {
        var nxt: uint = 0
        unsafe "cur is a committed WinUnwChunk slab under WinUnw.mu" {
            ch := raw.PtrCast[u8, WinUnwChunk](raw.FromAddr[u8](cur))
            nxt = (*ch).next
            for k in 0..WinUnwSlots {
                if (*ch).entries[k].base == u64(x_base) {
                    tbl := (*ch).entries[k].table
                    (*ch).entries[k].base = 0
                    (*ch).entries[k].table = 0
                    _ = RtlDeleteFunctionTable(raw.FromAddr[u8](Trunc[uint](tbl)))
                }
            }
        }
        cur = nxt
    }
}

WinUnwInstallUnreg() {
    var f: fn(uint) = WinUnwUnregAll
    unsafe "f's bytes are a function pointer written before the atomic hook stores it" {
        WinUnw.unreg.Store(raw.Read(raw.PtrCast[fn(uint), u64](raw.Of(&f))))
    }
}

/// VmCodeRegisterUnwind registers a Win64 `.pdata` RUNTIME_FUNCTION array
/// at [x_base + offset, x_base + offset + len) with base address x_base via
/// RtlAddFunctionTable. Returns 0 on success, -1 on OOM, or GetLastError's code.
export VmCodeRegisterUnwind(x_base: uint, x_total: int, offset: int, len: int): i64 {
    if len <= 0 || len % 12 != 0 || offset < 0 || offset + len > x_total {
        return 87
    }
    tbl_addr := x_base + Trunc[uint](offset)
    WinUnwInstallUnreg()
    WinUnwLock()
    defer WinUnwUnlock()
    var free_chunk: uint = 0
    var free_idx: int = -1
    var cur := WinUnw.head.Load()
    var prev: uint = 0
    for cur != 0 {
        var nxt: uint = 0
        unsafe "cur is a committed WinUnwChunk slab under WinUnw.mu" {
            ch := raw.PtrCast[u8, WinUnwChunk](raw.FromAddr[u8](cur))
            nxt = (*ch).next
            for k in 0..WinUnwSlots {
                var b := (*ch).entries[k].base
                if b == u64(x_base) && (*ch).entries[k].table == u64(tbl_addr) {
                    _ = RtlDeleteFunctionTable(raw.FromAddr[u8](tbl_addr))
                    (*ch).entries[k].base = 0
                    (*ch).entries[k].table = 0
                    b = 0
                }
                if b == 0 && free_chunk == 0 {
                    free_chunk = cur
                    free_idx = k
                }
            }
        }
        prev = cur
        cur = nxt
    }
    if free_chunk == 0 {
        p := Reserve(WinUnwPage, WinUnwPage)
        if raw.IsNull(p) {
            return -1
        }
        if !Commit(p, WinUnwPage) {
            Release(p, WinUnwPage)
            return -1
        }
        free_chunk = raw.Addr(p)
        free_idx = 0
        if prev == 0 {
            WinUnw.head.Store(free_chunk)
        } else {
            unsafe "prev is the tail WinUnwChunk slab under WinUnw.mu" {
                (*raw.PtrCast[u8, WinUnwChunk](raw.FromAddr[u8](prev))).next = free_chunk
            }
        }
    }
    unsafe "free_chunk is a committed WinUnwChunk slab and tbl_addr holds len/12 RUNTIME_FUNCTION entries" {
        if RtlAddFunctionTable(raw.FromAddr[u8](tbl_addr), Trunc[u32](len / 12), x_base) == 0 {
            e := i64(GetLastError())
            return if e != 0 { e } else { 87 }
        }
        ch := raw.PtrCast[u8, WinUnwChunk](raw.FromAddr[u8](free_chunk))
        (*ch).entries[free_idx] = WinUnwEntry(base: u64(x_base), table: u64(tbl_addr))
    }
    return 0
}

/// VmCodeUnregisterUnwind unregisters every dynamic function table
/// previously registered for region base x_base.
export VmCodeUnregisterUnwind(x_base: uint) {
    w := WinUnw.unreg.Load()
    if w == 0 {
        return
    }
    unsafe "w was installed by WinUnwInstallUnreg" {
        var f := raw.Read(raw.PtrCast[u64, fn(uint)](raw.Of(&w)))
        f(x_base)
    }
}
