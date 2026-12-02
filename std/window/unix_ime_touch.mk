// Why: Unix browser shells require clipboard I/O, monitor DPI/refresh queries,
// multi-touch event IDs and IME composition/preedit handling on both Linux
// (Wayland and X11) and macOS (Cocoa) without static C library link dependencies.
// What: ExecuteUnixRpc, UnixInitWindowImeTouch, UnixCleanupWindowImeTouch,
// UnixImeFocus, ApplyUnixImeRect and platform listeners/swizzles.
// How: resolves GLFW extended getters plus libwayland-client.so.0, libX11.so.6,
// or /usr/lib/libobjc.A.dylib via sys.DlOpen/sys.DlSymbol on the Unix window thread.

import std.atomic
import std.core
import std.raw
import std.rt
import std.sys

// CStringBytes returns a []u8 slice over a NUL-terminated C string.
CStringLen(p: *u8): int {
    if raw.IsNull(p) {
        return 0
    }
    var n := 0
    unsafe "caller passes a NUL-terminated C string" {
        for raw.Read(raw.Offset(p, n)) != 0 {
            n += 1
        }
    }
    return n
}

IsValidUtf8Slice(raw_s: []u8): bool {
    _ = str.From(raw_s) else { return false }
    return true
}

FnToUint[F: Plain](f: F): uint {
    val := f
    unsafe "caller asserts F is a scalar function pointer matching uint width" {
        return raw.Read(raw.PtrCast[F, uint](raw.Of(&val)))
    }
}

CopyValidUtf8ToHeap(h: &Heap, src_p: *u8, n: int): (ptr: *u8, len: int, ok: bool) {
    if n <= 0 || raw.IsNull(src_p) {
        return (ptr: raw.Null[u8](), len: 0, ok: true)
    }
    unsafe "src_p has at least n readable bytes owned on the window thread" {
        raw_s := raw.Slice(src_p, n)
        if !IsValidUtf8Slice(raw_s) {
            return (ptr: raw.Null[u8](), len: 0, ok: true)
        }
        out_p := h.Alloc().Bytes(n, 1)
        if raw.IsNull(out_p) {
            return (ptr: raw.Null[u8](), len: 0, ok: false)
        }
        dst := raw.SliceMut(out_p, n)
        for i in 0..n {
            dst[i] = raw_s[i]
        }
        return (ptr: out_p, len: n, ok: true)
    }
}

// ExecuteUnixRpc runs clipboard and monitor RPCs on the Linux/macOS window thread.
ExecuteUnixRpc(r: *WindowRec, p: *RpcPacket) {
    if !UnixWindowTarget() {
        return
    }
    unsafe "r and p are live on the Unix window thread" {
        w := (*r).native_handle.Load(atomic.Acquire)
        if w == 0 {
            (*p).err_kind = RpcErrClosed
            return
        }
        g := Glfw()
        if (*p).op == RpcGetClipboard {
            _ = (*g).get_error(raw.Null[*u8]())
            cstr := (*g).get_clipboard_string(w)
            if raw.IsNull(cstr) {
                err := (*g).get_error(raw.Null[*u8]())
                if err != 0 && err != 0x00010009 {
                    (*p).err_kind = RpcErrOs
                    (*p).os_code = i64(err)
                    return
                }
                (*p).out_len = 0
                return
            }
            n := CStringLen(cstr)
            res := CopyValidUtf8ToHeap(rt.ProcessHeap(), cstr, n)
            if !res.ok {
                (*p).err_kind = RpcErrOutOfMemory
                return
            }
            (*p).out_ptr = res.ptr
            (*p).out_len = res.len
            return
        }
        if (*p).op == RpcSetClipboard {
            _ = (*g).get_error(raw.Null[*u8]())
            var empty_cstr: [1]u8 = [0]
            c_in := if !raw.IsNull((*p).in_ptr) { (*p).in_ptr } else { raw.Data(empty_cstr[..]) }
            (*g).set_clipboard_string(w, c_in)
            err := (*g).get_error(raw.Null[*u8]())
            if err != 0 {
                (*p).err_kind = RpcErrOs
                (*p).os_code = i64(err)
            }
            return
        }
        if (*p).op == RpcMonitorInfo {
            var mon := (*g).get_window_monitor(w)
            if mon == 0 {
                var wx: i32 = 0
                var wy: i32 = 0
                var ww: i32 = 0
                var wh: i32 = 0
                (*g).get_window_pos(w, raw.OfMut(mut wx), raw.OfMut(mut wy))
                (*g).get_window_size(w, raw.OfMut(mut ww), raw.OfMut(mut wh))
                mon = UnixMonitor(wx, wy, ww, wh)
                if mon == 0 {
                    mon = (*g).get_primary_monitor()
                }
            }
            if mon == 0 {
                (*p).err_kind = RpcErrUnsupported
                return
            }
            var scale := UnixContentScale(w)
            if (*g).get_monitor_content_scale != 0 {
                var sx: f32 = 0.0
                var sy: f32 = 0.0
                raw.FnFromAddr[fn(uint, *f32, *f32)]((*g).get_monitor_content_scale)(mon, raw.OfMut(mut sx), raw.OfMut(mut sy))
                if sx > 0.0 {
                    scale = sx
                }
            }
            mode := (*g).get_video_mode(mon)
            var hz := 60
            var mw := 0
            var mh := 0
            if !raw.IsNull(mode) {
                if (*mode).refresh_rate > 0 {
                    hz = int((*mode).refresh_rate)
                }
                mw = int((*mode).width)
                mh = int((*mode).height)
            }
            if Target.os == core.Os.Macos {
                MacRefineMonitorInfo(w, mut scale, mut hz, mut mw, mut mh)
            }
            dpi := Cast[int](Cast[f64](scale) * 96.0 + 0.5)
            (*p).mon = MonitorInfo(dpi: dpi, scale: scale, refresh_hz: hz, width: mw, height: mh)
            return
        }
        (*p).err_kind = RpcErrUnsupported
    }
}

// UnixInitWindowImeTouch attaches Wayland, X11 or Cocoa IME and touch hooks to w.
UnixInitWindowImeTouch(r: *WindowRec, w: uint) {
    if Target.os == core.Os.Linux {
        if WlTryInitWindow(r, w) {
            return
        }
        X11TryInitWindow(r, w)
        return
    }
    if Target.os == core.Os.Macos {
        MacInitWindow(r, w)
    }
}

UnixCleanupWindowImeTouch(r: *WindowRec) {
    if Target.os == core.Os.Linux {
        WlCleanupWindow(r)
        X11CleanupWindow(r)
        return
    }
    if Target.os == core.Os.Macos {
        MacCleanupWindow(r)
    }
}

UnixImeFocus(r: *WindowRec, focused: bool) {
    if Target.os == core.Os.Linux {
        X11FocusWindow(r, focused)
        return
    }
    if Target.os == core.Os.Macos {
        unsafe "r is owned on the Unix thread" {
            if !focused && (*r).unix_marked {
                (*r).unix_marked = false
                empty: [0]u8 = []
                EmitImeBytes(r, sys.Now(), TagImePreedit, empty[..], 0, 0)
            }
        }
    }
}

ApplyUnixImeRect(r: *WindowRec, w: uint) {
    _ = w
    if Target.os == core.Os.Linux {
        WlUpdateImeRect(r)
        X11UpdateImeRect(r)
        return
    }
    // macOS queries WindowRec.ime_x/y/w/h dynamically inside firstRectForCharacterRange:actualRange:.
}

// ============================================================================
// Linux Wayland (wl_touch + zwp_text_input_v3)
// ============================================================================

struct WlMessage {
    name: uint
    signature: uint
    types: uint
}

struct WlInterface {
    name: uint
    version: i32
    method_count: i32
    methods: uint
    event_count: i32
    events: uint
}

struct WlState {
    rec: uint
    display: uint
    surface: uint
    registry: uint
    seat: uint
    touch: uint
    ti_mgr: uint
    ti: uint
    ti_active: bool
    touch_ids: [32]i32
    touch_used: [32]bool
    pending_preedit: *u8
    pending_preedit_len: int
    pending_cs: i32
    pending_ce: i32
    has_preedit: bool
    pending_commit: *u8
    pending_commit_len: int
    has_commit: bool
}

struct WlApi {
    wl_registry_iface: uint
    wl_seat_iface: uint
    wl_touch_iface: uint
    wl_surface_iface: uint
    ti_mgr_iface: uint
    ti_iface: uint
    marshal_ctor_ver: uint
    marshal_array: uint
    add_listener: uint
    proxy_destroy: uint
    roundtrip: uint
    reg_listener: [2]uint
    seat_listener: [2]uint
    touch_listener: [7]uint
    ti_listener: [6]uint
    null_types: [4]uint
    mgr_get_types: [2]uint
    surf_types: [1]uint
    mgr_methods: [2]WlMessage
    ti_methods: [8]WlMessage
    ti_events: [6]WlMessage
    ti_mgr_iface_data: WlInterface
    ti_iface_data: WlInterface
}

var WlPtr: atomic.Atomic[uint] = atomic.Atomic[uint].New(0)
var WlFailed: atomic.Atomic[u8] = atomic.Atomic[u8].New(0)

Wl(): *WlApi {
    unsafe "WlPtr stays allocated on ProcessHeap after EnsureWlApi succeeds" {
        return raw.FromAddr[WlApi](WlPtr.Load(atomic.Acquire))
    }
}

WlMarshalCtorVer(proxy: uint, opcode: u32, args: *u64, iface: uint, ver: u32): uint {
    unsafe "Wl() holds resolved libwayland-client function pointers" {
        return raw.FnFromAddr[fn(uint, u32, *u64, uint, u32): uint]((*Wl()).marshal_ctor_ver)(proxy, opcode, args, iface, ver)
    }
}

WlMarshalArray(proxy: uint, opcode: u32, args: *u64) {
    unsafe "Wl() holds resolved libwayland-client function pointers" {
        raw.FnFromAddr[fn(uint, u32, *u64)]((*Wl()).marshal_array)(proxy, opcode, args)
    }
}

WlAddListener(proxy: uint, vtable: *uint, data: uint): i32 {
    unsafe "Wl() holds resolved libwayland-client function pointers" {
        return raw.FnFromAddr[fn(uint, *uint, uint): i32]((*Wl()).add_listener)(proxy, vtable, data)
    }
}

WlProxyDestroy(proxy: uint) {
    unsafe "Wl() holds resolved libwayland-client function pointers" {
        raw.FnFromAddr[fn(uint)]((*Wl()).proxy_destroy)(proxy)
    }
}

WlRoundtrip(dpy: uint): i32 {
    unsafe "Wl() holds resolved libwayland-client function pointers" {
        return raw.FnFromAddr[fn(uint): i32]((*Wl()).roundtrip)(dpy)
    }
}

var WlStrTiMgrName: [26]u8 = [122, 119, 112, 95, 116, 101, 120, 116, 95, 105, 110, 112, 117, 116, 95, 109, 97, 110, 97, 103, 101, 114, 95, 118, 51, 0]
var WlStrTiName: [18]u8 = [122, 119, 112, 95, 116, 101, 120, 116, 95, 105, 110, 112, 117, 116, 95, 118, 51, 0]
var WlStrSeatName: [8]u8 = [119, 108, 95, 115, 101, 97, 116, 0]

var WlStrDestroy: [8]u8 = [100, 101, 115, 116, 114, 111, 121, 0]
var WlStrGetTi: [15]u8 = [103, 101, 116, 95, 116, 101, 120, 116, 95, 105, 110, 112, 117, 116, 0]
var WlStrEnable: [7]u8 = [101, 110, 97, 98, 108, 101, 0]
var WlStrDisable: [8]u8 = [100, 105, 115, 97, 98, 108, 101, 0]
var WlStrSetSurr: [21]u8 = [115, 101, 116, 95, 115, 117, 114, 114, 111, 117, 110, 100, 105, 110, 103, 95, 116, 101, 120, 116, 0]
var WlStrSetCause: [22]u8 = [115, 101, 116, 95, 116, 101, 120, 116, 95, 99, 104, 97, 110, 103, 101, 95, 99, 97, 117, 115, 101, 0]
var WlStrSetContent: [17]u8 = [115, 101, 116, 95, 99, 111, 110, 116, 101, 110, 116, 95, 116, 121, 112, 101, 0]
var WlStrSetCursor: [21]u8 = [115, 101, 116, 95, 99, 117, 114, 115, 111, 114, 95, 114, 101, 99, 116, 97, 110, 103, 108, 101, 0]
var WlStrCommit: [7]u8 = [99, 111, 109, 109, 105, 116, 0]
var WlStrEnter: [6]u8 = [101, 110, 116, 101, 114, 0]
var WlStrLeave: [6]u8 = [108, 101, 97, 118, 101, 0]
var WlStrPreedit: [15]u8 = [112, 114, 101, 101, 100, 105, 116, 95, 115, 116, 114, 105, 110, 103, 0]
var WlStrCommitStr: [14]u8 = [99, 111, 109, 109, 105, 116, 95, 115, 116, 114, 105, 110, 103, 0]
var WlStrDelSurr: [24]u8 = [100, 101, 108, 101, 116, 101, 95, 115, 117, 114, 114, 111, 117, 110, 100, 105, 110, 103, 95, 116, 101, 120, 116, 0]
var WlStrDone: [5]u8 = [100, 111, 110, 101, 0]

var WlSigEmpty: [1]u8 = [0]
var WlSigNo: [3]u8 = [110, 111, 0]
var WlSigSii: [4]u8 = [115, 105, 105, 0]
var WlSigU: [2]u8 = [117, 0]
var WlSigUu: [3]u8 = [117, 117, 0]
var WlSigIiii: [5]u8 = [105, 105, 105, 105, 0]
var WlSigO: [2]u8 = [111, 0]
var WlSigQsi: [5]u8 = [63, 115, 105, 105, 0]
var WlSigQs: [3]u8 = [63, 115, 0]

CStrEq(a: *u8, b: *u8): bool {
    if raw.IsNull(a) || raw.IsNull(b) {
        return false
    }
    var i := 0
    unsafe "a and b point to NUL-terminated C strings" {
        for {
            ca := raw.Read(raw.Offset(a, i))
            cb := raw.Read(raw.Offset(b, i))
            if ca != cb {
                return false
            }
            if ca == 0 {
                return true
            }
            i += 1
        }
    }
}

WlFail(h: uint): bool {
    if h != 0 {
        sys.DlClose(h)
    }
    WlFailed.Store(1, atomic.Release)
    return false
}

WlSym(h: uint, name: str): ?uint {
    s := GlfwSymbol(h, name) else { return none }
    return some(s)
}

EnsureWlApi(): bool {
    if Target.os != core.Os.Linux {
        return false
    }
    if WlPtr.Load(atomic.Acquire) != 0 {
        return true
    }
    if WlFailed.Load(atomic.Acquire) != 0 {
        return false
    }
    lib := sys.DlOpen("libwayland-client.so.0", 0)
    if lib.err != core.SysErr.None {
        return WlFail(0)
    }
    h := Trunc[uint](lib.value)
    ctor := WlSym(h, "wl_proxy_marshal_array_constructor_versioned") else { return WlFail(h) }
    marr := WlSym(h, "wl_proxy_marshal_array") else { return WlFail(h) }
    addl := WlSym(h, "wl_proxy_add_listener") else { return WlFail(h) }
    pdest := WlSym(h, "wl_proxy_destroy") else { return WlFail(h) }
    rtrip := WlSym(h, "wl_display_roundtrip") else { return WlFail(h) }
    reg_if := WlSym(h, "wl_registry_interface") else { return WlFail(h) }
    seat_if := WlSym(h, "wl_seat_interface") else { return WlFail(h) }
    touch_if := WlSym(h, "wl_touch_interface") else { return WlFail(h) }
    surf_if := WlSym(h, "wl_surface_interface") else { return WlFail(h) }
    unsafe "libwayland-client symbols and static interface descriptors are pinned for the process" {
        mem := rt.ProcessHeap().Alloc().Bytes(SizeOf[WlApi](), AlignOf[WlApi]())
        if raw.IsNull(mem) {
            return WlFail(h)
        }
        wla := raw.PtrCast[u8, WlApi](mem)
        raw.Write(wla, WlApi(
            wl_registry_iface: reg_if,
            wl_seat_iface: seat_if,
            wl_touch_iface: touch_if,
            wl_surface_iface: surf_if,
            ti_mgr_iface: 0,
            ti_iface: 0,
            marshal_ctor_ver: ctor,
            marshal_array: marr,
            add_listener: addl,
            proxy_destroy: pdest,
            roundtrip: rtrip,
            reg_listener: [FnToUint(WlOnRegGlobal), FnToUint(WlOnRegRemove)],
            seat_listener: [FnToUint(WlOnSeatCaps), FnToUint(WlOnSeatName)],
            touch_listener: [
                FnToUint(WlOnTouchDown),
                FnToUint(WlOnTouchUp),
                FnToUint(WlOnTouchMotion),
                FnToUint(WlOnTouchFrame),
                FnToUint(WlOnTouchCancel),
                FnToUint(WlOnTouchShape),
                FnToUint(WlOnTouchOrient),
            ],
            ti_listener: [
                FnToUint(WlOnTiEnter),
                FnToUint(WlOnTiLeave),
                FnToUint(WlOnTiPreedit),
                FnToUint(WlOnTiCommitStr),
                FnToUint(WlOnTiDelSurr),
                FnToUint(WlOnTiDone),
            ],
            null_types: [0; 4],
            mgr_get_types: [0, seat_if],
            surf_types: [surf_if],
            mgr_methods: [WlMessage(name: 0, signature: 0, types: 0); 2],
            ti_methods: [WlMessage(name: 0, signature: 0, types: 0); 8],
            ti_events: [WlMessage(name: 0, signature: 0, types: 0); 6],
            ti_mgr_iface_data: WlInterface(name: 0, version: 1, method_count: 2, methods: 0, event_count: 0, events: 0),
            ti_iface_data: WlInterface(name: 0, version: 1, method_count: 8, methods: 0, event_count: 6, events: 0),
        ))
        (*wla).ti_iface = raw.Addr(raw.Of(&(*wla).ti_iface_data))
        (*wla).ti_mgr_iface = raw.Addr(raw.Of(&(*wla).ti_mgr_iface_data))
        (*wla).mgr_get_types[0] = (*wla).ti_iface

        null_t := raw.Addr(raw.Data((*wla).null_types[..]))
        (*wla).mgr_methods[0] = WlMessage(name: raw.Addr(raw.Data(WlStrDestroy[..])), signature: raw.Addr(raw.Data(WlSigEmpty[..])), types: 0)
        (*wla).mgr_methods[1] = WlMessage(name: raw.Addr(raw.Data(WlStrGetTi[..])), signature: raw.Addr(raw.Data(WlSigNo[..])), types: raw.Addr(raw.Data((*wla).mgr_get_types[..])))
        (*wla).ti_mgr_iface_data = WlInterface(
            name: raw.Addr(raw.Data(WlStrTiMgrName[..])),
            version: 1,
            method_count: 2,
            methods: raw.Addr(raw.Data((*wla).mgr_methods[..])),
            event_count: 0,
            events: 0,
        )

        (*wla).ti_methods[0] = WlMessage(name: raw.Addr(raw.Data(WlStrDestroy[..])), signature: raw.Addr(raw.Data(WlSigEmpty[..])), types: 0)
        (*wla).ti_methods[1] = WlMessage(name: raw.Addr(raw.Data(WlStrEnable[..])), signature: raw.Addr(raw.Data(WlSigEmpty[..])), types: 0)
        (*wla).ti_methods[2] = WlMessage(name: raw.Addr(raw.Data(WlStrDisable[..])), signature: raw.Addr(raw.Data(WlSigEmpty[..])), types: 0)
        (*wla).ti_methods[3] = WlMessage(name: raw.Addr(raw.Data(WlStrSetSurr[..])), signature: raw.Addr(raw.Data(WlSigSii[..])), types: null_t)
        (*wla).ti_methods[4] = WlMessage(name: raw.Addr(raw.Data(WlStrSetCause[..])), signature: raw.Addr(raw.Data(WlSigU[..])), types: null_t)
        (*wla).ti_methods[5] = WlMessage(name: raw.Addr(raw.Data(WlStrSetContent[..])), signature: raw.Addr(raw.Data(WlSigUu[..])), types: null_t)
        (*wla).ti_methods[6] = WlMessage(name: raw.Addr(raw.Data(WlStrSetCursor[..])), signature: raw.Addr(raw.Data(WlSigIiii[..])), types: null_t)
        (*wla).ti_methods[7] = WlMessage(name: raw.Addr(raw.Data(WlStrCommit[..])), signature: raw.Addr(raw.Data(WlSigEmpty[..])), types: 0)

        surf_t := raw.Addr(raw.Data((*wla).surf_types[..]))
        (*wla).ti_events[0] = WlMessage(name: raw.Addr(raw.Data(WlStrEnter[..])), signature: raw.Addr(raw.Data(WlSigO[..])), types: surf_t)
        (*wla).ti_events[1] = WlMessage(name: raw.Addr(raw.Data(WlStrLeave[..])), signature: raw.Addr(raw.Data(WlSigO[..])), types: surf_t)
        (*wla).ti_events[2] = WlMessage(name: raw.Addr(raw.Data(WlStrPreedit[..])), signature: raw.Addr(raw.Data(WlSigQsi[..])), types: null_t)
        (*wla).ti_events[3] = WlMessage(name: raw.Addr(raw.Data(WlStrCommitStr[..])), signature: raw.Addr(raw.Data(WlSigQs[..])), types: null_t)
        (*wla).ti_events[4] = WlMessage(name: raw.Addr(raw.Data(WlStrDelSurr[..])), signature: raw.Addr(raw.Data(WlSigUu[..])), types: null_t)
        (*wla).ti_events[5] = WlMessage(name: raw.Addr(raw.Data(WlStrDone[..])), signature: raw.Addr(raw.Data(WlSigU[..])), types: null_t)
        (*wla).ti_iface_data = WlInterface(
            name: raw.Addr(raw.Data(WlStrTiName[..])),
            version: 1,
            method_count: 8,
            methods: raw.Addr(raw.Data((*wla).ti_methods[..])),
            event_count: 6,
            events: raw.Addr(raw.Data((*wla).ti_events[..])),
        )
        WlPtr.Store(raw.Addr(wla), atomic.Release)
        return true
    }
}

WlTryBindTextInput(st: *WlState) {
    unsafe "st owns seat and ti_mgr on the Unix window thread" {
        if (*st).ti != 0 || (*st).seat == 0 || (*st).ti_mgr == 0 {
            return
        }
        wla := Wl()
        var args: [2]u64 = [0, Trunc[u64]((*st).seat)]
        ti := WlMarshalCtorVer((*st).ti_mgr, 1, raw.Data(args[..]), (*wla).ti_iface, 1)
        if ti != 0 {
            (*st).ti = ti
            _ = WlAddListener(ti, raw.Data((*wla).ti_listener[..]), raw.Addr(st))
        }
    }
}

WlOnRegGlobal(data: uint, reg: uint, name: u32, iface: *u8, ver: u32) {
    if data == 0 {
        return
    }
    unsafe "data is a live WlState on the Unix window thread" {
        st := raw.FromAddr[WlState](data)
        wla := Wl()
        if (*st).seat == 0 && CStrEq(iface, raw.Data(WlStrSeatName[..])) {
            bind_ver := if ver < 7 { ver } else { 7 }
            var args: [4]u64 = [u64(name), Trunc[u64]((*raw.FromAddr[WlInterface]((*wla).wl_seat_iface)).name), u64(bind_ver), 0]
            seat := WlMarshalCtorVer(reg, 0, raw.Data(args[..]), (*wla).wl_seat_iface, bind_ver)
            if seat != 0 {
                (*st).seat = seat
                _ = WlAddListener(seat, raw.Data((*wla).seat_listener[..]), data)
                WlTryBindTextInput(st)
            }
            return
        }
        if (*st).ti_mgr == 0 && CStrEq(iface, raw.Data(WlStrTiMgrName[..])) {
            var args: [4]u64 = [u64(name), Trunc[u64](raw.Addr(raw.Data(WlStrTiMgrName[..]))), 1, 0]
            mgr := WlMarshalCtorVer(reg, 0, raw.Data(args[..]), (*wla).ti_mgr_iface, 1)
            if mgr != 0 {
                (*st).ti_mgr = mgr
                WlTryBindTextInput(st)
            }
        }
    }
}

WlOnRegRemove(data: uint, reg: uint, name: u32) {
    _ = data
    _ = reg
    _ = name
}

WlOnSeatCaps(data: uint, seat: uint, caps: u32) {
    if data == 0 {
        return
    }
    unsafe "data is a live WlState on the Unix window thread" {
        st := raw.FromAddr[WlState](data)
        wla := Wl()
        has_touch := (caps & 4) != 0
        if has_touch && (*st).touch == 0 {
            var args: [1]u64 = [0]
            t := WlMarshalCtorVer(seat, 3, raw.Data(args[..]), (*wla).wl_touch_iface, 1)
            if t != 0 {
                (*st).touch = t
                _ = WlAddListener(t, raw.Data((*wla).touch_listener[..]), data)
            }
        } else if !has_touch && (*st).touch != 0 {
            WlProxyDestroy((*st).touch)
            (*st).touch = 0
        }
    }
}

WlOnSeatName(data: uint, seat: uint, name: *u8) {
    _ = data
    _ = seat
    _ = name
}

WlFixedToClientX(r: *WindowRec, fx: i32): f32 {
    unsafe "r is live on the Unix thread" {
        return Cast[f32]((Cast[f64](fx) / 256.0) * (*r).unix_pixel_scale[0])
    }
}

WlFixedToClientY(r: *WindowRec, fy: i32): f32 {
    unsafe "r is live on the Unix thread" {
        return Cast[f32]((Cast[f64](fy) / 256.0) * (*r).unix_pixel_scale[1])
    }
}

WlFindTouchSlot(st: *WlState, id: i32, alloc_if_missing: bool): int {
    unsafe "st is live on the Unix thread" {
        var free_idx := -1
        for i in 0..32 {
            if (*st).touch_used[i] {
                if (*st).touch_ids[i] == id {
                    return i
                }
            } else if free_idx < 0 {
                free_idx = i
            }
        }
        if alloc_if_missing && free_idx >= 0 {
            (*st).touch_used[free_idx] = true
            (*st).touch_ids[free_idx] = id
            return free_idx
        }
        return -1
    }
}

WlOnTouchDown(data: uint, touch: uint, serial: u32, time_ms: u32, surface: uint, id: i32, x: i32, y: i32) {
    _ = touch
    _ = serial
    _ = time_ms
    if data == 0 {
        return
    }
    unsafe "data is a live WlState on the Unix window thread" {
        st := raw.FromAddr[WlState](data)
        if surface != (*st).surface || (*st).rec == 0 {
            return
        }
        if WlFindTouchSlot(st, id, true) < 0 {
            return
        }
        r := raw.FromAddr[WindowRec]((*st).rec)
        tid := 1 + Trunc[u32](id)
        EmitEvent(r, sys.Now(), EventKind.Touch(phase: TouchPhase.Begin, x: WlFixedToClientX(r, x), y: WlFixedToClientY(r, y), id: tid), true)
    }
}

WlOnTouchUp(data: uint, touch: uint, serial: u32, time_ms: u32, id: i32) {
    _ = touch
    _ = serial
    _ = time_ms
    if data == 0 {
        return
    }
    unsafe "data is a live WlState on the Unix window thread" {
        st := raw.FromAddr[WlState](data)
        slot := WlFindTouchSlot(st, id, false)
        if slot < 0 || (*st).rec == 0 {
            return
        }
        (*st).touch_used[slot] = false
        r := raw.FromAddr[WindowRec]((*st).rec)
        EmitEvent(r, sys.Now(), EventKind.Touch(phase: TouchPhase.End, x: 0.0, y: 0.0, id: 1 + Trunc[u32](id)), true)
    }
}

WlOnTouchMotion(data: uint, touch: uint, time_ms: u32, id: i32, x: i32, y: i32) {
    _ = touch
    _ = time_ms
    if data == 0 {
        return
    }
    unsafe "data is a live WlState on the Unix window thread" {
        st := raw.FromAddr[WlState](data)
        if WlFindTouchSlot(st, id, false) < 0 || (*st).rec == 0 {
            return
        }
        r := raw.FromAddr[WindowRec]((*st).rec)
        EmitEvent(r, sys.Now(), EventKind.Touch(phase: TouchPhase.Move, x: WlFixedToClientX(r, x), y: WlFixedToClientY(r, y), id: 1 + Trunc[u32](id)), false)
    }
}

WlOnTouchFrame(data: uint, touch: uint) {
    _ = data
    _ = touch
}

WlOnTouchCancel(data: uint, touch: uint) {
    _ = touch
    if data == 0 {
        return
    }
    unsafe "data is a live WlState on the Unix window thread" {
        st := raw.FromAddr[WlState](data)
        if (*st).rec == 0 {
            return
        }
        r := raw.FromAddr[WindowRec]((*st).rec)
        at := sys.Now()
        for i in 0..32 {
            if (*st).touch_used[i] {
                (*st).touch_used[i] = false
                EmitEvent(r, at, EventKind.Touch(phase: TouchPhase.Cancel, x: 0.0, y: 0.0, id: 1 + Trunc[u32]((*st).touch_ids[i])), true)
            }
        }
    }
}

WlOnTouchShape(data: uint, touch: uint, id: i32, major: i32, minor: i32) {
    _ = data
    _ = touch
    _ = id
    _ = major
    _ = minor
}

WlOnTouchOrient(data: uint, touch: uint, id: i32, orient: i32) {
    _ = data
    _ = touch
    _ = id
    _ = orient
}

WlSendCursorRect(st: *WlState, r: *WindowRec) {
    unsafe "st and r are live on the Unix window thread" {
        if (*st).ti == 0 || !(*st).ti_active {
            return
        }
        sx := if (*r).unix_pixel_scale[0] > 0.0 { (*r).unix_pixel_scale[0] } else { 1.0 }
        sy := if (*r).unix_pixel_scale[1] > 0.0 { (*r).unix_pixel_scale[1] } else { 1.0 }
        lx := Cast[i32](Cast[f64]((*r).ime_x) / sx + 0.5)
        ly := Cast[i32](Cast[f64]((*r).ime_y) / sy + 0.5)
        lw := Cast[i32](Cast[f64]((*r).ime_w) / sx + 0.5)
        lh := Cast[i32](Cast[f64]((*r).ime_h) / sy + 0.5)
        var rargs: [4]u64 = [u64(Trunc[u32](lx)), u64(Trunc[u32](ly)), u64(Trunc[u32](lw)), u64(Trunc[u32](lh))]
        WlMarshalArray((*st).ti, 6, raw.Data(rargs[..]))
        var cargs: [1]u64 = [0]
        WlMarshalArray((*st).ti, 7, raw.Data(cargs[..]))
    }
}

WlOnTiEnter(data: uint, ti: uint, surface: uint) {
    if data == 0 {
        return
    }
    unsafe "data is a live WlState on the Unix window thread" {
        st := raw.FromAddr[WlState](data)
        if surface != (*st).surface || (*st).rec == 0 {
            return
        }
        (*st).ti_active = true
        var eargs: [1]u64 = [0]
        WlMarshalArray(ti, 1, raw.Data(eargs[..]))
        WlSendCursorRect(st, raw.FromAddr[WindowRec]((*st).rec))
    }
}

WlOnTiLeave(data: uint, ti: uint, surface: uint) {
    if data == 0 {
        return
    }
    unsafe "data is a live WlState on the Unix window thread" {
        st := raw.FromAddr[WlState](data)
        if surface != (*st).surface {
            return
        }
        (*st).ti_active = false
        var dargs: [1]u64 = [0]
        WlMarshalArray(ti, 2, raw.Data(dargs[..]))
        WlMarshalArray(ti, 7, raw.Data(dargs[..]))
        if (*st).rec != 0 {
            r := raw.FromAddr[WindowRec]((*st).rec)
            if (*r).unix_marked {
                (*r).unix_marked = false
                empty: [0]u8 = []
                EmitImeBytes(r, sys.Now(), TagImePreedit, empty[..], 0, 0)
            }
        }
    }
}

WlFreePending(st: *WlState) {
    unsafe "st holds pending buffers allocated from rt.ProcessHeap" {
        a := rt.ProcessHeap().Alloc()
        if !raw.IsNull((*st).pending_preedit) && (*st).pending_preedit_len > 0 {
            a.FreeBytes((*st).pending_preedit, (*st).pending_preedit_len, 1)
        }
        (*st).pending_preedit = raw.Null[u8]()
        (*st).pending_preedit_len = 0
        (*st).has_preedit = false
        if !raw.IsNull((*st).pending_commit) && (*st).pending_commit_len > 0 {
            a.FreeBytes((*st).pending_commit, (*st).pending_commit_len, 1)
        }
        (*st).pending_commit = raw.Null[u8]()
        (*st).pending_commit_len = 0
        (*st).has_commit = false
    }
}

WlOnTiPreedit(data: uint, ti: uint, text: *u8, cursor_begin: i32, cursor_end: i32) {
    _ = ti
    if data == 0 {
        return
    }
    unsafe "data is a live WlState on the Unix window thread" {
        st := raw.FromAddr[WlState](data)
        if !raw.IsNull((*st).pending_preedit) && (*st).pending_preedit_len > 0 {
            rt.ProcessHeap().Alloc().FreeBytes((*st).pending_preedit, (*st).pending_preedit_len, 1)
        }
        (*st).pending_preedit = raw.Null[u8]()
        (*st).pending_preedit_len = 0
        n := CStringLen(text)
        res := CopyValidUtf8ToHeap(rt.ProcessHeap(), text, n)
        (*st).pending_preedit = res.ptr
        (*st).pending_preedit_len = res.len
        (*st).pending_cs = if cursor_begin < 0 { 0 } else { cursor_begin }
        (*st).pending_ce = if cursor_end < (*st).pending_cs { (*st).pending_cs } else { cursor_end }
        (*st).has_preedit = res.ok
    }
}

WlOnTiCommitStr(data: uint, ti: uint, text: *u8) {
    _ = ti
    if data == 0 {
        return
    }
    unsafe "data is a live WlState on the Unix window thread" {
        st := raw.FromAddr[WlState](data)
        if !raw.IsNull((*st).pending_commit) && (*st).pending_commit_len > 0 {
            rt.ProcessHeap().Alloc().FreeBytes((*st).pending_commit, (*st).pending_commit_len, 1)
        }
        (*st).pending_commit = raw.Null[u8]()
        (*st).pending_commit_len = 0
        n := CStringLen(text)
        res := CopyValidUtf8ToHeap(rt.ProcessHeap(), text, n)
        (*st).pending_commit = res.ptr
        (*st).pending_commit_len = res.len
        (*st).has_commit = res.ok
    }
}

WlOnTiDelSurr(data: uint, ti: uint, before_len: u32, after_len: u32) {
    _ = data
    _ = ti
    _ = before_len
    _ = after_len
}

WlOnTiDone(data: uint, ti: uint, serial: u32) {
    _ = ti
    _ = serial
    if data == 0 {
        return
    }
    unsafe "data is a live WlState on the Unix window thread" {
        st := raw.FromAddr[WlState](data)
        if (*st).rec != 0 {
            r := raw.FromAddr[WindowRec]((*st).rec)
            at := sys.Now()
            if (*st).has_commit {
                cslice := if !raw.IsNull((*st).pending_commit) && (*st).pending_commit_len > 0 {
                    raw.Slice((*st).pending_commit, (*st).pending_commit_len)
                } else {
                    raw.Slice(raw.Null[u8](), 0)
                }
                EmitImeBytes(r, at, TagImeCommit, cslice, 0, 0)
                if !(*st).has_preedit {
                    (*r).unix_marked = false
                }
            }
            if (*st).has_preedit {
                pslice := if !raw.IsNull((*st).pending_preedit) && (*st).pending_preedit_len > 0 {
                    raw.Slice((*st).pending_preedit, (*st).pending_preedit_len)
                } else {
                    raw.Slice(raw.Null[u8](), 0)
                }
                (*r).unix_marked = (*st).pending_preedit_len > 0
                EmitImeBytes(r, at, TagImePreedit, pslice, int((*st).pending_cs), int((*st).pending_ce))
            } else if (*r).unix_marked && !(*st).has_commit {
                (*r).unix_marked = false
                empty: [0]u8 = []
                EmitImeBytes(r, at, TagImePreedit, empty[..], 0, 0)
            }
        }
        WlFreePending(st)
    }
}

WlTryInitWindow(r: *WindowRec, w: uint): bool {
    if Target.os != core.Os.Linux {
        return false
    }
    unsafe "Glfw() is initialized on the Unix window thread" {
        g := Glfw()
        if (*g).get_wayland_display == 0 || (*g).get_wayland_surface == 0 {
            return false
        }
        dpy := raw.FnFromAddr[fn(): uint]((*g).get_wayland_display)()
        surf := raw.FnFromAddr[fn(uint): uint]((*g).get_wayland_surface)(w)
        if dpy == 0 || surf == 0 {
            return false
        }
        if !EnsureWlApi() {
            return true
        }
        mem := rt.ProcessHeap().Alloc().Bytes(SizeOf[WlState](), AlignOf[WlState]())
        if raw.IsNull(mem) {
            return true
        }
        st := raw.PtrCast[u8, WlState](mem)
        raw.Write(st, WlState(
            rec: raw.Addr(r),
            display: dpy,
            surface: surf,
            registry: 0,
            seat: 0,
            touch: 0,
            ti_mgr: 0,
            ti: 0,
            ti_active: false,
            touch_ids: [0; 32],
            touch_used: [false; 32],
            pending_preedit: raw.Null[u8](),
            pending_preedit_len: 0,
            pending_cs: 0,
            pending_ce: 0,
            has_preedit: false,
            pending_commit: raw.Null[u8](),
            pending_commit_len: 0,
            has_commit: false,
        ))
        wla := Wl()
        var args: [1]u64 = [0]
        reg := WlMarshalCtorVer(dpy, 1, raw.Data(args[..]), (*wla).wl_registry_iface, 1)
        if reg == 0 {
            rt.ProcessHeap().Alloc().FreeBytes(mem, SizeOf[WlState](), AlignOf[WlState]())
            return true
        }
        (*st).registry = reg
        (*r).unix_ime_aux = raw.Addr(st)
        _ = WlAddListener(reg, raw.Data((*wla).reg_listener[..]), raw.Addr(st))
        _ = WlRoundtrip(dpy)
        return true
    }
}

WlUpdateImeRect(r: *WindowRec) {
    unsafe "r may own a live WlState on the Unix window thread" {
        if (*r).unix_ime_aux == 0 {
            return
        }
        st := raw.FromAddr[WlState]((*r).unix_ime_aux)
        WlSendCursorRect(st, r)
    }
}

WlCleanupWindow(r: *WindowRec) {
    unsafe "r owns unix_ime_aux when Wayland is active" {
        addr := (*r).unix_ime_aux
        if addr == 0 {
            return
        }
        (*r).unix_ime_aux = 0
        st := raw.FromAddr[WlState](addr)
        WlFreePending(st)
        if (*st).ti != 0 {
            var dargs: [1]u64 = [0]
            WlMarshalArray((*st).ti, 0, raw.Data(dargs[..]))
            WlProxyDestroy((*st).ti)
        }
        if (*st).ti_mgr != 0 {
            var margs: [1]u64 = [0]
            WlMarshalArray((*st).ti_mgr, 0, raw.Data(margs[..]))
            WlProxyDestroy((*st).ti_mgr)
        }
        if (*st).touch != 0 {
            WlProxyDestroy((*st).touch)
        }
        if (*st).seat != 0 {
            WlProxyDestroy((*st).seat)
        }
        if (*st).registry != 0 {
            WlProxyDestroy((*st).registry)
        }
        rt.ProcessHeap().Alloc().FreeBytes(raw.PtrCast[WlState, u8](st), SizeOf[WlState](), AlignOf[WlState]())
    }
}

// ============================================================================
// Linux X11 (XIM / XIC spot positioning & focus)
// ============================================================================

struct X11Point {
    x: i16
    y: i16
}

struct X11Api {
    xopen_im: uint
    xclose_im: uint
    xcreate_ic: uint
    xset_ic_values: uint
    xva_list: uint
    xdestroy_ic: uint
    xset_ic_focus: uint
    xunset_ic_focus: uint
    xfree: uint
}

var X11Ptr: atomic.Atomic[uint] = atomic.Atomic[uint].New(0)
var X11Failed: atomic.Atomic[u8] = atomic.Atomic[u8].New(0)

X11(): *X11Api {
    unsafe "X11Ptr stays allocated on ProcessHeap after EnsureX11Api succeeds" {
        return raw.FromAddr[X11Api](X11Ptr.Load(atomic.Acquire))
    }
}

var XStrInputStyle: [11]u8 = [105, 110, 112, 117, 116, 83, 116, 121, 108, 101, 0]
var XStrClientWin: [13]u8 = [99, 108, 105, 101, 110, 116, 87, 105, 110, 100, 111, 119, 0]
var XStrFocusWin: [12]u8 = [102, 111, 99, 117, 115, 87, 105, 110, 100, 111, 119, 0]
var XStrPreeditAttr: [18]u8 = [112, 114, 101, 101, 100, 105, 116, 65, 116, 116, 114, 105, 98, 117, 116, 101, 115, 0]
var XStrSpotLoc: [13]u8 = [115, 112, 111, 116, 76, 111, 99, 97, 116, 105, 111, 110, 0]

X11Fail(h: uint): bool {
    if h != 0 {
        sys.DlClose(h)
    }
    X11Failed.Store(1, atomic.Release)
    return false
}

X11Sym(h: uint, name: str): ?uint {
    s := GlfwSymbol(h, name) else { return none }
    return some(s)
}

EnsureX11Api(): bool {
    if Target.os != core.Os.Linux {
        return false
    }
    if X11Ptr.Load(atomic.Acquire) != 0 {
        return true
    }
    if X11Failed.Load(atomic.Acquire) != 0 {
        return false
    }
    lib := sys.DlOpen("libX11.so.6", 0)
    if lib.err != core.SysErr.None {
        return X11Fail(0)
    }
    h := Trunc[uint](lib.value)
    s_open := X11Sym(h, "XOpenIM") else { return X11Fail(h) }
    s_close := X11Sym(h, "XCloseIM") else { return X11Fail(h) }
    s_create := X11Sym(h, "XCreateIC") else { return X11Fail(h) }
    s_setv := X11Sym(h, "XSetICValues") else { return X11Fail(h) }
    s_va := X11Sym(h, "XVaCreateNestedList") else { return X11Fail(h) }
    s_dest := X11Sym(h, "XDestroyIC") else { return X11Fail(h) }
    s_foc := X11Sym(h, "XSetICFocus") else { return X11Fail(h) }
    s_unfoc := X11Sym(h, "XUnsetICFocus") else { return X11Fail(h) }
    s_free := X11Sym(h, "XFree") else { return X11Fail(h) }
    unsafe "libX11 function addresses live for the lifetime of the process" {
        mem := rt.ProcessHeap().Alloc().Bytes(SizeOf[X11Api](), AlignOf[X11Api]())
        if raw.IsNull(mem) {
            return X11Fail(h)
        }
        x := raw.PtrCast[u8, X11Api](mem)
        raw.Write(x, X11Api(
            xopen_im: s_open,
            xclose_im: s_close,
            xcreate_ic: s_create,
            xset_ic_values: s_setv,
            xva_list: s_va,
            xdestroy_ic: s_dest,
            xset_ic_focus: s_foc,
            xunset_ic_focus: s_unfoc,
            xfree: s_free,
        ))
        X11Ptr.Store(raw.Addr(x), atomic.Release)
        return true
    }
}

X11TryInitWindow(r: *WindowRec, w: uint) {
    if Target.os != core.Os.Linux {
        return
    }
    unsafe "Glfw() is live on the Linux window thread" {
        g := Glfw()
        if (*g).get_x11_display == 0 || (*g).get_x11_window == 0 {
            return
        }
        dpy := raw.FnFromAddr[fn(): uint]((*g).get_x11_display)()
        xwin := raw.FnFromAddr[fn(uint): uint]((*g).get_x11_window)(w)
        if dpy == 0 || xwin == 0 || !EnsureX11Api() {
            return
        }
        x := X11()
        xim := raw.FnFromAddr[fn(uint, uint, uint, uint): uint]((*x).xopen_im)(dpy, 0, 0, 0)
        if xim == 0 {
            return
        }
        // XIMPreeditNothing | XIMStatusNothing = 0x0008 | 0x0400 = 0x0408.
        xic := raw.FnFromAddr[fn(uint, *u8, i32, *u8, uint, *u8, uint, uint): uint]((*x).xcreate_ic)(
            xim,
            raw.Data(XStrInputStyle[..]),
            0x0408,
            raw.Data(XStrClientWin[..]),
            xwin,
            raw.Data(XStrFocusWin[..]),
            xwin,
            0,
        )
        if xic == 0 {
            _ = raw.FnFromAddr[fn(uint): i32]((*x).xclose_im)(xim)
            return
        }
        (*r).unix_ime_ctx = xic
        (*r).unix_touch_aux = xim
    }
}

X11FocusWindow(r: *WindowRec, focused: bool) {
    if X11Ptr.Load(atomic.Acquire) == 0 {
        return
    }
    unsafe "r is live on the Linux window thread" {
        xic := (*r).unix_ime_ctx
        if xic == 0 {
            return
        }
        x := X11()
        if focused {
            raw.FnFromAddr[fn(uint)]((*x).xset_ic_focus)(xic)
        } else {
            raw.FnFromAddr[fn(uint)]((*x).xunset_ic_focus)(xic)
        }
    }
}

X11UpdateImeRect(r: *WindowRec) {
    if X11Ptr.Load(atomic.Acquire) == 0 {
        return
    }
    unsafe "r is live on the Linux window thread" {
        xic := (*r).unix_ime_ctx
        if xic == 0 {
            return
        }
        x := X11()
        var pt := X11Point(x: Trunc[i16]((*r).ime_x), y: Trunc[i16]((*r).ime_y + (*r).ime_h))
        nested := raw.FnFromAddr[fn(i32, *u8, *X11Point, uint): uint]((*x).xva_list)(0, raw.Data(XStrSpotLoc[..]), raw.OfMut(mut pt), 0)
        if nested != 0 {
            _ = raw.FnFromAddr[fn(uint, *u8, uint, uint): *u8]((*x).xset_ic_values)(xic, raw.Data(XStrPreeditAttr[..]), nested, 0)
            _ = raw.FnFromAddr[fn(uint): i32]((*x).xfree)(nested)
        }
    }
}

X11CleanupWindow(r: *WindowRec) {
    if X11Ptr.Load(atomic.Acquire) == 0 {
        return
    }
    unsafe "r owns unix_ime_ctx and unix_touch_aux when X11 is active" {
        x := X11()
        if (*r).unix_ime_ctx != 0 {
            raw.FnFromAddr[fn(uint)]((*x).xdestroy_ic)((*r).unix_ime_ctx)
            (*r).unix_ime_ctx = 0
        }
        if (*r).unix_touch_aux != 0 {
            _ = raw.FnFromAddr[fn(uint): i32]((*x).xclose_im)((*r).unix_touch_aux)
            (*r).unix_touch_aux = 0
        }
    }
}

// ============================================================================
// macOS Cocoa (NSTextInputClient swizzle, NSEvent touch IDs, ProMotion Hz)
// ============================================================================

struct NsRange {
    location: u64
    length: u64
}

struct NsPoint {
    x: f64
    y: f64
}

struct NsSize {
    width: f64
    height: f64
}

struct NsRect {
    origin: NsPoint
    size: NsSize
}

struct MacTouchSlot {
    used: bool
    identity: uint
    id: u32
}

struct MacTouchState {
    next_id: u32
    slots: [32]MacTouchSlot
}

struct MacApi {
    swizzled: bool
    msg_send: uint
    msg_send_stret: uint
    get_class: uint
    sel_reg: uint
    get_method: uint
    method_get_imp: uint
    method_set_imp: uint
    class_add_method: uint
    sel_screen: uint
    sel_backing_scale: uint
    sel_max_fps: uint
    sel_responds: uint
    sel_content_view: uint
    sel_window: uint
    sel_string: uint
    sel_utf8: uint
    sel_len_enc: uint
    sel_bounds: uint
    sel_is_flipped: uint
    sel_conv_to_screen: uint
    sel_all_touches: uint
    sel_touches_phase: uint
    sel_all_objs: uint
    sel_count: uint
    sel_obj_at: uint
    sel_identity: uint
    sel_loc_in_view: uint
    orig_set_marked: uint
    orig_unmark: uint
    orig_insert_text: uint
    orig_first_rect: uint
    orig_touches_began: uint
    orig_touches_moved: uint
    orig_touches_ended: uint
    orig_touches_cancelled: uint
}

var MacPtr: atomic.Atomic[uint] = atomic.Atomic[uint].New(0)
var MacFailed: atomic.Atomic[u8] = atomic.Atomic[u8].New(0)

Mac(): *MacApi {
    unsafe "MacPtr stays allocated on ProcessHeap after EnsureMacApi succeeds" {
        return raw.FromAddr[MacApi](MacPtr.Load(atomic.Acquire))
    }
}

var MacStrLib: [25]u8 = [47, 117, 115, 114, 47, 108, 105, 98, 47, 108, 105, 98, 111, 98, 106, 99, 46, 65, 46, 100, 121, 108, 105, 98, 0]
var MacSelScreen: [7]u8 = [115, 99, 114, 101, 101, 110, 0]
var MacSelScale: [19]u8 = [98, 97, 99, 107, 105, 110, 103, 83, 99, 97, 108, 101, 70, 97, 99, 116, 111, 114, 0]
var MacSelFps: [23]u8 = [109, 97, 120, 105, 109, 117, 109, 70, 114, 97, 109, 101, 115, 80, 101, 114, 83, 101, 99, 111, 110, 100, 0]
var MacSelResponds: [20]u8 = [114, 101, 115, 112, 111, 110, 100, 115, 84, 111, 83, 101, 108, 101, 99, 116, 111, 114, 58, 0]
var MacSelContentView: [12]u8 = [99, 111, 110, 116, 101, 110, 116, 86, 105, 101, 119, 0]
var MacSelWindow: [7]u8 = [119, 105, 110, 100, 111, 119, 0]
var MacSelString: [7]u8 = [115, 116, 114, 105, 110, 103, 0]
var MacSelUtf8: [11]u8 = [85, 84, 70, 56, 83, 116, 114, 105, 110, 103, 0]
var MacSelBounds: [7]u8 = [98, 111, 117, 110, 100, 115, 0]
var MacSelFlipped: [10]u8 = [105, 115, 70, 108, 105, 112, 112, 101, 100, 0]
var MacSelAllObjs: [11]u8 = [97, 108, 108, 79, 98, 106, 101, 99, 116, 115, 0]
var MacSelCount: [6]u8 = [99, 111, 117, 110, 116, 0]
var MacSelObjAt: [15]u8 = [111, 98, 106, 101, 99, 116, 65, 116, 73, 110, 100, 101, 120, 58, 0]
var MacSelIdentity: [9]u8 = [105, 100, 101, 110, 116, 105, 116, 121, 0]
var MacSelLocInView: [16]u8 = [108, 111, 99, 97, 116, 105, 111, 110, 73, 110, 86, 105, 101, 119, 58, 0]
var MacClsView: [16]u8 = [71, 76, 70, 87, 67, 111, 110, 116, 101, 110, 116, 86, 105, 101, 119, 0]
var MacSelUnmark: [11]u8 = [117, 110, 109, 97, 114, 107, 84, 101, 120, 116, 0]
var MacSelInsert: [29]u8 = [105, 110, 115, 101, 114, 116, 84, 101, 120, 116, 58, 114, 101, 112, 108, 97, 99, 101, 109, 101, 110, 116, 82, 97, 110, 103, 101, 58, 0]
var MacSelTouchBegan: [23]u8 = [116, 111, 117, 99, 104, 101, 115, 66, 101, 103, 97, 110, 87, 105, 116, 104, 69, 118, 101, 110, 116, 58, 0]
var MacSelTouchMoved: [23]u8 = [116, 111, 117, 99, 104, 101, 115, 77, 111, 118, 101, 100, 87, 105, 116, 104, 69, 118, 101, 110, 116, 58, 0]
var MacSelTouchEnded: [23]u8 = [116, 111, 117, 99, 104, 101, 115, 69, 110, 100, 101, 100, 87, 105, 116, 104, 69, 118, 101, 110, 116, 58, 0]
var MacSelTouchCancelled: [27]u8 = [116, 111, 117, 99, 104, 101, 115, 67, 97, 110, 99, 101, 108, 108, 101, 100, 87, 105, 116, 104, 69, 118, 101, 110, 116, 58, 0]

var MacStrLenEncZ: [28]u8 = [108, 101, 110, 103, 116, 104, 79, 102, 66, 121, 116, 101, 115, 85, 115, 105, 110, 103, 69, 110, 99, 111, 100, 105, 110, 103, 58, 0]
var MacStrConvScreenZ: [21]u8 = [99, 111, 110, 118, 101, 114, 116, 82, 101, 99, 116, 84, 111, 83, 99, 114, 101, 101, 110, 58, 0]
var MacStrTouchesPhaseZ: [29]u8 = [116, 111, 117, 99, 104, 101, 115, 77, 97, 116, 99, 104, 105, 110, 103, 80, 104, 97, 115, 101, 58, 105, 110, 86, 105, 101, 119, 58, 0]
var MacStrSetMarkedZ: [46]u8 = [115, 101, 116, 77, 97, 114, 107, 101, 100, 84, 101, 120, 116, 58, 115, 101, 108, 101, 99, 116, 101, 100, 82, 97, 110, 103, 101, 58, 114, 101, 112, 108, 97, 99, 101, 109, 101, 110, 116, 82, 97, 110, 103, 101, 58, 0]
var MacStrFirstRectZ: [40]u8 = [102, 105, 114, 115, 116, 82, 101, 99, 116, 70, 111, 114, 67, 104, 97, 114, 97, 99, 116, 101, 114, 82, 97, 110, 103, 101, 58, 97, 99, 116, 117, 97, 108, 82, 97, 110, 103, 101, 58, 0]
var MacStrTypeVoidEvent: [8]u8 = [118, 64, 58, 64, 0, 0, 0, 0]

MacSym(h: uint, name: str): ?uint {
    s := GlfwSymbol(h, name) else { return none }
    return some(s)
}

MacFail(): bool {
    MacFailed.Store(1, atomic.Release)
    return false
}

EnsureMacApi(): bool {
    if Target.os != core.Os.Macos {
        return false
    }
    if MacPtr.Load(atomic.Acquire) != 0 {
        return true
    }
    if MacFailed.Load(atomic.Acquire) != 0 {
        return false
    }
    lib := sys.DlOpen("/usr/lib/libobjc.A.dylib", 0)
    if lib.err != core.SysErr.None {
        return MacFail()
    }
    h := Trunc[uint](lib.value)
    s_send := MacSym(h, "objc_msgSend") else { return MacFail() }
    s_cls := MacSym(h, "objc_getClass") else { return MacFail() }
    s_sel := MacSym(h, "sel_registerName") else { return MacFail() }
    s_gm := MacSym(h, "class_getInstanceMethod") else { return MacFail() }
    s_mi := MacSym(h, "method_getImplementation") else { return MacFail() }
    s_msi := MacSym(h, "method_setImplementation") else { return MacFail() }
    s_cam := MacSym(h, "class_addMethod") else { return MacFail() }
    s_stret := GlfwSymbol(h, "objc_msgSend_stret") else { 0 }
    unsafe "libobjc symbols stay loaded in the process" {
        mem := rt.ProcessHeap().Alloc().Bytes(SizeOf[MacApi](), AlignOf[MacApi]())
        if raw.IsNull(mem) {
            return MacFail()
        }
        mc := raw.PtrCast[u8, MacApi](mem)
        sel_reg := raw.FnFromAddr[fn(*u8): uint](s_sel)
        raw.Write(mc, MacApi(
            swizzled: false,
            msg_send: s_send,
            msg_send_stret: if s_stret != 0 { s_stret } else { s_send },
            get_class: s_cls,
            sel_reg: s_sel,
            get_method: s_gm,
            method_get_imp: s_mi,
            method_set_imp: s_msi,
            class_add_method: s_cam,
            sel_screen: sel_reg(raw.Data(MacSelScreen[..])),
            sel_backing_scale: sel_reg(raw.Data(MacSelScale[..])),
            sel_max_fps: sel_reg(raw.Data(MacSelFps[..])),
            sel_responds: sel_reg(raw.Data(MacSelResponds[..])),
            sel_content_view: sel_reg(raw.Data(MacSelContentView[..])),
            sel_window: sel_reg(raw.Data(MacSelWindow[..])),
            sel_string: sel_reg(raw.Data(MacSelString[..])),
            sel_utf8: sel_reg(raw.Data(MacSelUtf8[..])),
            sel_len_enc: sel_reg(raw.Data(MacStrLenEncZ[..])),
            sel_bounds: sel_reg(raw.Data(MacSelBounds[..])),
            sel_is_flipped: sel_reg(raw.Data(MacSelFlipped[..])),
            sel_conv_to_screen: sel_reg(raw.Data(MacStrConvScreenZ[..])),
            sel_all_touches: 0,
            sel_touches_phase: sel_reg(raw.Data(MacStrTouchesPhaseZ[..])),
            sel_all_objs: sel_reg(raw.Data(MacSelAllObjs[..])),
            sel_count: sel_reg(raw.Data(MacSelCount[..])),
            sel_obj_at: sel_reg(raw.Data(MacSelObjAt[..])),
            sel_identity: sel_reg(raw.Data(MacSelIdentity[..])),
            sel_loc_in_view: sel_reg(raw.Data(MacSelLocInView[..])),
            orig_set_marked: 0,
            orig_unmark: 0,
            orig_insert_text: 0,
            orig_first_rect: 0,
            orig_touches_began: 0,
            orig_touches_moved: 0,
            orig_touches_ended: 0,
            orig_touches_cancelled: 0,
        ))
        MacPtr.Store(raw.Addr(mc), atomic.Release)
        return true
    }
}

MacFindRecByView(ns_view: uint): *WindowRec {
    if ns_view == 0 || MacPtr.Load(atomic.Acquire) == 0 {
        unsafe "null sentinel on non-match" {
            return raw.Null[WindowRec]()
        }
    }
    unsafe "ns_view is a live GLFWContentView on carrier zero" {
        mc := Mac()
        ns_win := raw.FnFromAddr[fn(uint, uint): uint]((*mc).msg_send)(ns_view, (*mc).sel_window)
        if ns_win == 0 {
            return raw.Null[WindowRec]()
        }
        var cur := ThreadWinHead.Load(atomic.Relaxed)
        for cur != 0 {
            r := raw.FromAddr[WindowRec](cur)
            if (*r).unix_ime_ctx == ns_win {
                return r
            }
            cur = (*r).win_next
        }
        return raw.Null[WindowRec]()
    }
}

MacExtractUtf8(obj: uint): (ptr: *u8, len: int) {
    if obj == 0 || MacPtr.Load(atomic.Acquire) == 0 {
        return (ptr: raw.Null[u8](), len: 0)
    }
    unsafe "obj is an Objective-C NSString or NSAttributedString" {
        mc := Mac()
        var ns_str := obj
        has_string := raw.FnFromAddr[fn(uint, uint, uint): u8]((*mc).msg_send)(obj, (*mc).sel_responds, (*mc).sel_string)
        if has_string != 0 {
            ns_str = raw.FnFromAddr[fn(uint, uint): uint]((*mc).msg_send)(obj, (*mc).sel_string)
        }
        if ns_str == 0 {
            return (ptr: raw.Null[u8](), len: 0)
        }
        // NSUTF8StringEncoding = 4.
        n := raw.FnFromAddr[fn(uint, uint, u64): uint]((*mc).msg_send)(ns_str, (*mc).sel_len_enc, 4)
        cptr := raw.FnFromAddr[fn(uint, uint): *u8]((*mc).msg_send)(ns_str, (*mc).sel_utf8)
        if raw.IsNull(cptr) || n == 0 {
            return (ptr: raw.Null[u8](), len: 0)
        }
        return (ptr: cptr, len: Cast[int](n))
    }
}

MacUtf8ByteOffsetAtUtf16(bytes: []u8, utf16_idx: u64): int {
    var i := 0
    var units: u64 = 0
    n := bytes.Len()
    for i < n && units < utf16_idx {
        b0 := u32(bytes[i])
        if b0 < 0x80 {
            units += 1
            i += 1
        } else if (b0 & 0xE0) == 0xC0 && i + 1 < n {
            units += 1
            i += 2
        } else if (b0 & 0xF0) == 0xE0 && i + 2 < n {
            units += 1
            i += 3
        } else if (b0 & 0xF8) == 0xF0 && i + 3 < n {
            units += 2
            i += 4
        } else {
            units += 1
            i += 1
        }
    }
    return i
}

MacCountScalars(bytes: []u8): int {
    var i := 0
    var count := 0
    n := bytes.Len()
    for i < n {
        b0 := u32(bytes[i])
        count += 1
        if b0 < 0x80 { i += 1 } else if (b0 & 0xE0) == 0xC0 { i += 2 } else if (b0 & 0xF0) == 0xE0 { i += 3 } else { i += 4 }
    }
    return count
}

MacOnSetMarkedText(self_view: uint, sel: uint, str_obj: uint, sel_range: NsRange, rep_range: NsRange) {
    unsafe "called by Cocoa AppKit on carrier zero with GLFWContentView self_view" {
        r := MacFindRecByView(self_view)
        if !raw.IsNull(r) {
            got := MacExtractUtf8(str_obj)
            if got.len > 0 && !raw.IsNull(got.ptr) {
                raw_s := raw.Slice(got.ptr, got.len)
                if IsValidUtf8Slice(raw_s) {
                    cs := MacUtf8ByteOffsetAtUtf16(raw_s, sel_range.location)
                    ce := MacUtf8ByteOffsetAtUtf16(raw_s, sel_range.location + sel_range.length)
                    (*r).unix_marked = true
                    EmitImeBytes(r, sys.Now(), TagImePreedit, raw_s, cs, ce)
                }
            } else {
                (*r).unix_marked = false
                empty: [0]u8 = []
                EmitImeBytes(r, sys.Now(), TagImePreedit, empty[..], 0, 0)
            }
        }
        mc := Mac()
        if (*mc).orig_set_marked != 0 {
            raw.FnFromAddr[fn(uint, uint, uint, NsRange, NsRange)]((*mc).orig_set_marked)(self_view, sel, str_obj, sel_range, rep_range)
        }
    }
}

MacOnUnmarkText(self_view: uint, sel: uint) {
    unsafe "called by Cocoa AppKit on carrier zero" {
        r := MacFindRecByView(self_view)
        if !raw.IsNull(r) && (*r).unix_marked {
            (*r).unix_marked = false
            empty: [0]u8 = []
            EmitImeBytes(r, sys.Now(), TagImePreedit, empty[..], 0, 0)
        }
        mc := Mac()
        if (*mc).orig_unmark != 0 {
            raw.FnFromAddr[fn(uint, uint)]((*mc).orig_unmark)(self_view, sel)
        }
    }
}

MacOnInsertText(self_view: uint, sel: uint, str_obj: uint, rep_range: NsRange) {
    unsafe "called by Cocoa AppKit on carrier zero" {
        r := MacFindRecByView(self_view)
        if !raw.IsNull(r) {
            got := MacExtractUtf8(str_obj)
            if got.len > 0 && !raw.IsNull(got.ptr) {
                raw_s := raw.Slice(got.ptr, got.len)
                if IsValidUtf8Slice(raw_s) && ((*r).unix_marked || MacCountScalars(raw_s) > 1) {
                    (*r).unix_marked = false
                    EmitImeBytes(r, sys.Now(), TagImeCommit, raw_s, 0, 0)
                    return
                }
            } else if (*r).unix_marked {
                (*r).unix_marked = false
                empty: [0]u8 = []
                EmitImeBytes(r, sys.Now(), TagImePreedit, empty[..], 0, 0)
            }
        }
        mc := Mac()
        if (*mc).orig_insert_text != 0 {
            raw.FnFromAddr[fn(uint, uint, uint, NsRange)]((*mc).orig_insert_text)(self_view, sel, str_obj, rep_range)
        }
    }
}

MacMsgRect(obj: uint, sel: uint): NsRect {
    unsafe "Mac() msg_send / msg_send_stret matches target C ABI for NsRect" {
        mc := Mac()
        if Target.arch == core.Arch.Arm64 {
            return raw.FnFromAddr[fn(uint, uint): NsRect]((*mc).msg_send)(obj, sel)
        }
        return raw.FnFromAddr[fn(uint, uint): NsRect]((*mc).msg_send_stret)(obj, sel)
    }
}

MacConvRectToScreen(win: uint, rect: NsRect): NsRect {
    unsafe "Mac() msg_send / msg_send_stret matches target C ABI for NsRect" {
        mc := Mac()
        if Target.arch == core.Arch.Arm64 {
            return raw.FnFromAddr[fn(uint, uint, NsRect): NsRect]((*mc).msg_send)(win, (*mc).sel_conv_to_screen, rect)
        }
        return raw.FnFromAddr[fn(uint, uint, NsRect): NsRect]((*mc).msg_send_stret)(win, (*mc).sel_conv_to_screen, rect)
    }
}

MacOnFirstRect(self_view: uint, sel: uint, range: NsRange, actual: *NsRange): NsRect {
    unsafe "called by Cocoa AppKit on carrier zero" {
        mc := Mac()
        r := MacFindRecByView(self_view)
        if !raw.IsNull(r) {
            sx := if (*r).unix_pixel_scale[0] > 0.0 { (*r).unix_pixel_scale[0] } else { 1.0 }
            sy := if (*r).unix_pixel_scale[1] > 0.0 { (*r).unix_pixel_scale[1] } else { 1.0 }
            lx := Cast[f64]((*r).ime_x) / sx
            ly := Cast[f64]((*r).ime_y) / sy
            lw := Cast[f64]((*r).ime_w) / sx
            lh := Cast[f64]((*r).ime_h) / sy
            bounds := MacMsgRect(self_view, (*mc).sel_bounds)
            flipped := raw.FnFromAddr[fn(uint, uint): u8]((*mc).msg_send)(self_view, (*mc).sel_is_flipped) != 0
            cy := if flipped { ly } else { bounds.size.height - (ly + lh) }
            local_rc := NsRect(origin: NsPoint(x: lx, y: cy), size: NsSize(width: lw, height: lh))
            if !raw.IsNull(actual) {
                raw.Write(actual, range)
            }
            return MacConvRectToScreen((*r).unix_ime_ctx, local_rc)
        }
        if (*mc).orig_first_rect != 0 {
            return raw.FnFromAddr[fn(uint, uint, NsRange, *NsRange): NsRect]((*mc).orig_first_rect)(self_view, sel, range, actual)
        }
        return NsRect(origin: NsPoint(x: 0.0, y: 0.0), size: NsSize(width: 0.0, height: 0.0))
    }
}

MacMapTouchId(ts: *MacTouchState, identity: uint, phase: TouchPhase): u32 {
    unsafe "ts belongs to the active window on carrier zero" {
        for i in 0..32 {
            if (*ts).slots[i].used && (*ts).slots[i].identity == identity {
                tid := (*ts).slots[i].id
                match phase {
                    TouchPhase.End | TouchPhase.Cancel { (*ts).slots[i].used = false }
                    _ {}
                }
                return tid
            }
        }
        for i in 0..32 {
            if !(*ts).slots[i].used {
                (*ts).next_id += 1
                if (*ts).next_id == 0 {
                    (*ts).next_id = 1
                }
                tid := (*ts).next_id
                match phase {
                    TouchPhase.End | TouchPhase.Cancel { return tid }
                    _ {
                        (*ts).slots[i] = MacTouchSlot(used: true, identity: identity, id: tid)
                        return tid
                    }
                }
            }
        }
        return 1
    }
}

MacDispatchTouchEvent(self_view: uint, ns_event: uint, phase: TouchPhase, ns_phase_mask: u64) {
    unsafe "self_view and ns_event are live Objective-C objects on carrier zero" {
        r := MacFindRecByView(self_view)
        if raw.IsNull(r) || (*r).unix_touch_aux == 0 {
            return
        }
        mc := Mac()
        ts := raw.FromAddr[MacTouchState]((*r).unix_touch_aux)
        set_obj := raw.FnFromAddr[fn(uint, uint, u64, uint): uint]((*mc).msg_send)(ns_event, (*mc).sel_touches_phase, ns_phase_mask, self_view)
        if set_obj == 0 {
            return
        }
        arr := raw.FnFromAddr[fn(uint, uint): uint]((*mc).msg_send)(set_obj, (*mc).sel_all_objs)
        if arr == 0 {
            return
        }
        cnt := raw.FnFromAddr[fn(uint, uint): uint]((*mc).msg_send)(arr, (*mc).sel_count)
        bounds := MacMsgRect(self_view, (*mc).sel_bounds)
        flipped := raw.FnFromAddr[fn(uint, uint): u8]((*mc).msg_send)(self_view, (*mc).sel_is_flipped) != 0
        at := sys.Now()
        immediate := match phase {
            TouchPhase.Move { false }
            _ { true }
        }
        for i in 0..Cast[int](cnt) {
            touch_obj := raw.FnFromAddr[fn(uint, uint, uint): uint]((*mc).msg_send)(arr, (*mc).sel_obj_at, Cast[uint](i))
            if touch_obj == 0 {
                continue
            }
            ident := raw.FnFromAddr[fn(uint, uint): uint]((*mc).msg_send)(touch_obj, (*mc).sel_identity)
            pt := raw.FnFromAddr[fn(uint, uint, uint): NsPoint]((*mc).msg_send)(touch_obj, (*mc).sel_loc_in_view, self_view)
            ly := if flipped { pt.y } else { bounds.size.height - pt.y }
            px := Cast[f32](pt.x * (*r).unix_pixel_scale[0])
            py := Cast[f32](ly * (*r).unix_pixel_scale[1])
            tid := MacMapTouchId(ts, ident, phase)
            EmitEvent(r, at, EventKind.Touch(phase: phase, x: px, y: py, id: tid), immediate)
        }
    }
}

MacOnTouchesBegan(self_view: uint, sel: uint, ev: uint) {
    MacDispatchTouchEvent(self_view, ev, TouchPhase.Begin, 1)
    unsafe "calls saved AppKit IMP on carrier zero" {
        orig := (*Mac()).orig_touches_began
        if orig != 0 {
            raw.FnFromAddr[fn(uint, uint, uint)](orig)(self_view, sel, ev)
        }
    }
}

MacOnTouchesMoved(self_view: uint, sel: uint, ev: uint) {
    MacDispatchTouchEvent(self_view, ev, TouchPhase.Move, 2)
    unsafe "calls saved AppKit IMP on carrier zero" {
        orig := (*Mac()).orig_touches_moved
        if orig != 0 {
            raw.FnFromAddr[fn(uint, uint, uint)](orig)(self_view, sel, ev)
        }
    }
}

MacOnTouchesEnded(self_view: uint, sel: uint, ev: uint) {
    MacDispatchTouchEvent(self_view, ev, TouchPhase.End, 8)
    unsafe "calls saved AppKit IMP on carrier zero" {
        orig := (*Mac()).orig_touches_ended
        if orig != 0 {
            raw.FnFromAddr[fn(uint, uint, uint)](orig)(self_view, sel, ev)
        }
    }
}

MacOnTouchesCancelled(self_view: uint, sel: uint, ev: uint) {
    MacDispatchTouchEvent(self_view, ev, TouchPhase.Cancel, 16)
    unsafe "calls saved AppKit IMP on carrier zero" {
        orig := (*Mac()).orig_touches_cancelled
        if orig != 0 {
            raw.FnFromAddr[fn(uint, uint, uint)](orig)(self_view, sel, ev)
        }
    }
}

MacSwizzleMethod(mc: *MacApi, cls: uint, sel_name: *u8, new_imp: uint, orig_out: *uint) {
    unsafe "called once during Cocoa setup on carrier zero" {
        sel := raw.FnFromAddr[fn(*u8): uint]((*mc).sel_reg)(sel_name)
        m := raw.FnFromAddr[fn(uint, uint): uint]((*mc).get_method)(cls, sel)
        if m != 0 {
            raw.Write(orig_out, raw.FnFromAddr[fn(uint, uint): uint]((*mc).method_set_imp)(m, new_imp))
        } else {
            _ = raw.FnFromAddr[fn(uint, uint, uint, *u8): u8]((*mc).class_add_method)(cls, sel, new_imp, raw.Data(MacStrTypeVoidEvent[..]))
        }
    }
}

MacInstallSwizzles() {
    if !EnsureMacApi() {
        return
    }
    unsafe "installs Objective-C IMP overrides on GLFWContentView on carrier zero" {
        mc := Mac()
        if (*mc).swizzled {
            return
        }
        (*mc).swizzled = true
        cls := raw.FnFromAddr[fn(*u8): uint]((*mc).get_class)(raw.Data(MacClsView[..]))
        if cls == 0 {
            return
        }
        MacSwizzleMethod(mc, cls, raw.Data(MacStrSetMarkedZ[..]), FnToUint(MacOnSetMarkedText), raw.OfMut(mut (*mc).orig_set_marked))
        MacSwizzleMethod(mc, cls, raw.Data(MacSelUnmark[..]), FnToUint(MacOnUnmarkText), raw.OfMut(mut (*mc).orig_unmark))
        MacSwizzleMethod(mc, cls, raw.Data(MacSelInsert[..]), FnToUint(MacOnInsertText), raw.OfMut(mut (*mc).orig_insert_text))
        MacSwizzleMethod(mc, cls, raw.Data(MacStrFirstRectZ[..]), FnToUint(MacOnFirstRect), raw.OfMut(mut (*mc).orig_first_rect))
        MacSwizzleMethod(mc, cls, raw.Data(MacSelTouchBegan[..]), FnToUint(MacOnTouchesBegan), raw.OfMut(mut (*mc).orig_touches_began))
        MacSwizzleMethod(mc, cls, raw.Data(MacSelTouchMoved[..]), FnToUint(MacOnTouchesMoved), raw.OfMut(mut (*mc).orig_touches_moved))
        MacSwizzleMethod(mc, cls, raw.Data(MacSelTouchEnded[..]), FnToUint(MacOnTouchesEnded), raw.OfMut(mut (*mc).orig_touches_ended))
        MacSwizzleMethod(mc, cls, raw.Data(MacSelTouchCancelled[..]), FnToUint(MacOnTouchesCancelled), raw.OfMut(mut (*mc).orig_touches_cancelled))
    }
}

MacInitWindow(r: *WindowRec, w: uint) {
    if Target.os != core.Os.Macos {
        return
    }
    unsafe "Glfw() is live on carrier zero" {
        g := Glfw()
        if (*g).get_cocoa_window == 0 || !EnsureMacApi() {
            return
        }
        ns_win := raw.FnFromAddr[fn(uint): uint]((*g).get_cocoa_window)(w)
        if ns_win == 0 {
            return
        }
        MacInstallSwizzles()
        (*r).unix_ime_ctx = ns_win
        ts_ptr := rt.ProcessHeap().Alloc().Bytes(SizeOf[MacTouchState](), AlignOf[MacTouchState]())
        if !raw.IsNull(ts_ptr) {
            ts := raw.PtrCast[u8, MacTouchState](ts_ptr)
            raw.Write(ts, MacTouchState(next_id: 0, slots: [MacTouchSlot(used: false, identity: 0, id: 0); 32]))
            (*r).unix_touch_aux = raw.Addr(ts)
        }
    }
}

MacCleanupWindow(r: *WindowRec) {
    unsafe "r owns unix_touch_aux on macOS" {
        (*r).unix_ime_ctx = 0
        if (*r).unix_touch_aux != 0 {
            rt.ProcessHeap().Alloc().FreeBytes(raw.FromAddr[u8]((*r).unix_touch_aux), SizeOf[MacTouchState](), AlignOf[MacTouchState]())
            (*r).unix_touch_aux = 0
        }
    }
}

MacRefineMonitorInfo(w: uint, scale: mut f32, hz: mut int, mw: mut int, mh: mut int) {
    if Target.os != core.Os.Macos {
        return
    }
    unsafe "Glfw() and Mac API run on carrier zero" {
        g := Glfw()
        if (*g).get_cocoa_window == 0 || !EnsureMacApi() {
            return
        }
        ns_win := raw.FnFromAddr[fn(uint): uint]((*g).get_cocoa_window)(w)
        if ns_win == 0 {
            return
        }
        mc := Mac()
        scr := raw.FnFromAddr[fn(uint, uint): uint]((*mc).msg_send)(ns_win, (*mc).sel_screen)
        if scr == 0 {
            return
        }
        bs := raw.FnFromAddr[fn(uint, uint): f64]((*mc).msg_send)(scr, (*mc).sel_backing_scale)
        if bs > 0.0 {
            *scale = Cast[f32](bs)
            if *mw > 0 && *mh > 0 {
                *mw = Cast[int](Cast[f64](*mw) * bs + 0.5)
                *mh = Cast[int](Cast[f64](*mh) * bs + 0.5)
            }
        }
        if raw.FnFromAddr[fn(uint, uint, uint): u8]((*mc).msg_send)(scr, (*mc).sel_responds, (*mc).sel_max_fps) != 0 {
            fps := raw.FnFromAddr[fn(uint, uint): i64]((*mc).msg_send)(scr, (*mc).sel_max_fps)
            if fps > 0 {
                *hz = int(fps)
            }
        }
    }
}
