// Why: a panic must end the process with one report line and status 101 even
// when writing that report panics again, before the report (in the panic
// hook's call) or in the report itself.
// What: the RT-Nested blocks, over Reporting's stages (panic.mk) and
// CallPanicHook (hook.mk).
// How: the message is a str whose bytes lie at address 8, which no process
// maps, so reading it faults, and the fault is a panic on the reporting
// thread. With a message after the text, CallPanicHook joins the pieces before
// the hook is called, so the fault comes there; with the message alone, it
// comes in the report. Each block's name asks for exit 101 and the fixed line
// the runtime prints when the report cannot be written.

import std.raw

// Unreadable is a str of four bytes at address 8: reading any of them faults.
Unreadable(): str {
    unsafe "a str only the report reads; its bytes lie in the unmapped first page" {
        return raw.Str(raw.FromAddr[u8](8), 4)
    }
}

test "RT-Nested-Hook a fault while the panic hook's message is joined, and again in the report, ends with one line [exit 101: panic: (the report could not be written)]" {
    Report(7, raw.Null[Site](), "assert", Unreadable())
}

test "RT-Nested-Report a fault in the report ends with one line [exit 101: panic: (the report could not be written)]" {
    Panic(Unreadable())
}
