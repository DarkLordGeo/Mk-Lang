// verdict: ok
// note: a precision witness for the const value rule (the fetch dogfood's transfer.Limits shape): the default client limits with the caller's decoders, returned `from decoders`. DefaultClientLimits' value reaches no memory that takes stores (proxy, allow and secure none, decoders empty), so the copy holds no such static, and the program is accepted. url.Url is a read-only `view struct`, so a reference to one takes no store by its type either, and the const's type alone gives the same verdict: mutant M-D756-constvalue-precision, which judges the const by its type, accepts it too. G756-const-mutexref-ok and G756-const-mutexref-order-ok, whose const holds `?&Mutex[?&i32]`, are the row's witnesses
import std.http
import std.compress

Limits(decoders: []compress.Content): http.ClientLimits from decoders {
    var l := http.DefaultClientLimits
    l.decoders = decoders
    return l
}
