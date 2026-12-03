// Why: under --backend=native every function here is emitted by the native
// backend, which lowers each `become` to a jump that replaces the frame; a
// chain of 10,000,000 of them overflows the 16 MiB main stack unless every
// one does.
// What: the chains: Count (itself), Even and Odd (each other), Ping and
// Ping2 (through probe and keep, LLVM's code, directly and through fn
// values), Many (twelve parameters, eight of them on the Win64 stack),
// Carry (aggregates by value and by pointer, a result in memory), Tick (an
// interior-mutable parameter passed on by pointer), Gcd (a tail call into
// std), Talk (an error result, printing from tail-called frames), Entry
// (keep's callee-saved probe calls it), and Fall and Leaf (a panic after
// becomes).
// How: each chain's result folds in its step count, so a skipped or
// repeated step changes the printed line; Count and Ping keep the lowest
// and highest stack pointer probe.Sp saw, which must be equal, and Even and
// Odd count the frames whose callee saw a misaligned stack.
import probe
import std.atomic
import std.math

export struct Pt {
    export x: i32
    export y: i32
}

// Big travels by pointer on Win64 and is returned through a hidden pointer.
export struct Big {
    export a: int
    export b: int
    export c: int
}

// Pair travels by pointer on Win64 and in two registers on System V.
export struct Pair {
    export a: int
    export b: int
}

// Tally travels by pointer on Win64; its counter changes through a shared
// reference although the parameter is not var.
export struct Tally {
    export hits: atomic.AtomicInt
    export base: int
    export step: int
}

Low(lo: u64, sp: u64): u64 {
    if sp < lo {
        return sp
    }
    return lo
}

High(hi: u64, sp: u64): u64 {
    if sp > hi {
        return sp
    }
    return hi
}

// Flat is acc when the stack pointer never moved (lo == hi), else -1.
Flat(acc: int, lo: u64, hi: u64): int {
    if lo == hi {
        return acc
    }
    return -1
}

export Count(n: int, acc: int, lo: u64, hi: u64): int {
    sp := probe.Sp()
    if n == 0 {
        return Flat(acc, Low(lo, sp), High(hi, sp))
    }
    become Count(n - 1, acc + n % 7, Low(lo, sp), High(hi, sp))
}

// Even and Odd add 1 to bad for each frame whose call of probe.Align saw a
// misaligned stack.
export Even(n: int, acc: int, bad: int): int {
    var b := bad
    if probe.Align() != 0 {
        b += 1
    }
    if n == 0 {
        return acc * 1000 + b
    }
    become Odd(n - 1, acc + 2, b)
}

export Odd(n: int, acc: int, bad: int): int {
    var b := bad
    if probe.Align() != 0 {
        b += 1
    }
    if n == 0 {
        return acc * 1000 + b
    }
    become Even(n - 1, acc - 1, b)
}

// Ping and Ping2 are the native half of a four-function cycle: Ping becomes
// probe.Relay (LLVM, named), which becomes Ping2 (native, through a fn
// value), which becomes keep.Pong (LLVM, through a fn value), which becomes
// Ping (named). Only Ping reads the stack pointer.
export Ping(n: int, acc: int, lo: u64, hi: u64, h: &probe.Hops): int {
    sp := probe.Sp()
    if n <= 0 {
        return Flat(acc, Low(lo, sp), High(hi, sp))
    }
    become probe.Relay(n - 1, acc + 1, Low(lo, sp), High(hi, sp), h)
}

export Ping2(n: int, acc: int, lo: u64, hi: u64, h: &probe.Hops): int {
    f := h.fns[1]
    become f(n - 1, acc * 3 % 1000003, lo, hi, h)
}

// Many rotates its integers and its floats through their positions; on
// Win64 the last eight parameters are on the stack, so each step reads the
// incoming argument area it overwrites.
export Many(a: int, b: f64, c: int, d: f64, e: int, f: f64, g: int, h: f64, i: int, j: f64, p: Pt, n: int): int {
    if n == 0 {
        fl := b * 1.0 + d * 10.0 + f * 100.0 + h * 1000.0 + j * 10000.0
        return a + c * 10 + e * 100 + g * 1000 + i * 10000 + Cast[int](fl) * 100000 + int(p.x) * 7 + int(p.y)
    }
    become Many(c, d, e, f, g, h, i, j, a, b, Pt(x: p.y, y: p.x + 1), n - 1)
}

// Carry passes on its own b and q by pointer and returns through its
// caller's hidden result pointer; p is register-sized and changes.
export Carry(b: Big, q: Pair, p: Pt, n: int): Big {
    if n == 0 {
        return Big(a: b.a + q.a, b: b.b + q.b + int(p.x), c: b.c + int(p.y))
    }
    become Carry(b, q, Pt(x: p.x + 1, y: p.y - 2), n - 1)
}

// Tick adds 1 to t's counter through a shared reference and passes t on:
// the callee must see every step's change.
export Tick(t: Tally, n: int): int {
    _ = t.hits.Add(1)
    if n == 0 {
        return Cast[int](t.hits.Load()) + t.base * t.step
    }
    become Tick(t, n - 1)
}

// Gcd walks a and b down by Euclid's step, then becomes std.math's Gcd.
export Gcd(a: u64, b: u64): u64 {
    if b == 0 {
        return a
    }
    if a < 1000000 {
        become math.Gcd(a, b)
    }
    become Gcd(b, a % b)
}

// Talk prints a line from a tail-called frame every 2,500,000 steps; its
// result carries an error set.
export Talk(sys: &System, n: int, acc: int): WriteError!int {
    if n % 2500000 == 0 {
        try sys.Print("talk {n} {acc}\n", (n, acc))
    }
    if n == 0 {
        return acc
    }
    become Talk(sys, n - 1, acc + n % 3)
}

// Entry is what keep.Keep calls with the callee-saved registers loaded: a
// chain through Count and a fn value.
export Entry(n: int): int {
    f := Twice
    become f(n)
}

Twice(n: int): int {
    max: u64 = 18446744073709551615
    return Count(n, 0, max, 0) * 2
}

// Leaf reads xs[i]; Fall reaches it after n becomes and one through a fn
// value.
export Leaf(xs: []int, n: int, i: int): int {
    return xs[i] + n
}

export Fall(xs: []int, n: int, i: int): int {
    if n == 0 {
        f := Leaf
        become f(xs, n, i)
    }
    become Fall(xs, n - 1, i + 1)
}
