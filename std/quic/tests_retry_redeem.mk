// Why: a Retry token proves the client's address once; if a captured token
// could be presented again within its lifetime, it would open connection
// after connection without the address check (RFC 9000 8.1.4). The memory
// that prevents it must stay bounded under a flood of tokens.
//
// What: tests for RetryTokenKey.Redeem: a token is valid once, a failed
// presentation does not spend it, VerifyRetryToken stays non-spending, the
// table never grows past RetryRedeemCap, and a token that left the table, or
// was issued before one that did, is still refused.
//
// How: tokens are made with MakeRetryToken over a std.sim Io at chosen issue
// times and redeemed at a fixed now within their lifetime, for IPv4 and IPv6
// clients.

import std.net
import std.sim

RrV4(d: u8, port: u16): net.Addr {
    return net.Addr(ip: [198, 51, 100, d, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0], port: port, v6: false)
}

RrV6(d: u8, port: u16): net.Addr {
    return net.Addr(ip: [0x20, 0x01, 0x0d, 0xb8, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, d], port: port, v6: true)
}

RrValid(r: RetryTokenResult): bool {
    return match r {
        .Valid { true }
        _ { false }
    }
}

RrInvalid(r: RetryTokenResult): bool {
    return match r {
        .InvalidRetry { true }
        _ { false }
    }
}

test "a redeemed Retry token is refused when presented again" (sys: &System) {
    var clk := try sim.Sim.New(sys.arena, 1)
    defer clk.Free()
    io := clk.Io()
    var key := try RetryTokenKey.New(io)
    defer key.Wipe()
    odcid := CidFromSlice(b"\x83\x94\xc8\xf0\x3e\x51\x57\x08")
    clients: [2]net.Addr = [RrV4(7, 443), RrV6(7, 443)]
    base: i64 = 50_000_000_000
    for k in 0..2 {
        cli := clients[k]
        var tok: [MaxRetryTokenLen]u8 = [0; MaxRetryTokenLen]
        n := MakeRetryToken(io, &key, &cli, &odcid, base, mut tok[..])
        Assert(n > 0)
        // VerifyRetryToken does not spend a token: it is checked before the
        // connection is made, and again when it is.
        Assert(RrValid(VerifyRetryToken(&key, tok[0..n], &cli, base + 1, RetryTokenMaxAgeNs)))
        Assert(RrValid(VerifyRetryToken(&key, tok[0..n], &cli, base + 1, RetryTokenMaxAgeNs)))
        match key.Redeem(tok[0..n], &cli, base + 2, RetryTokenMaxAgeNs) {
            .Valid(odcid: got) { Assert(CidEqual(&got, &odcid)) }
            _ { Assert(false) }
        }
        Assert(key.seen_n == k + 1)
        for r in 0..3 {
            Assert(RrInvalid(key.Redeem(tok[0..n], &cli, base + 3 + i64(r), RetryTokenMaxAgeNs)))
        }
        Assert(key.seen_n == k + 1)
    }
}

test "a Retry token that fails its check is not spent" (sys: &System) {
    var clk := try sim.Sim.New(sys.arena, 1)
    defer clk.Free()
    io := clk.Io()
    var key := try RetryTokenKey.New(io)
    defer key.Wipe()
    odcid := CidFromSlice(b"\x01\x02\x03\x04\x05\x06\x07\x08")
    cli := RrV4(9, 5000)
    base: i64 = 70_000_000_000
    var tok: [MaxRetryTokenLen]u8 = [0; MaxRetryTokenLen]
    n := MakeRetryToken(io, &key, &cli, &odcid, base, mut tok[..])
    Assert(n > 0)
    var bad: [MaxRetryTokenLen]u8 = [0; MaxRetryTokenLen]
    (mut bad[0..n]).CopyFrom(tok[0..n])
    bad[n - 1] = bad[n - 1] ^ 0x80

    // Table: another IP, another port, the other family, too old, issued in
    // the future, tampered.
    other_ip := RrV4(10, 5000)
    other_port := RrV4(9, 5001)
    other_fam := RrV6(9, 5000)
    Assert(RrInvalid(key.Redeem(tok[0..n], &other_ip, base, RetryTokenMaxAgeNs)))
    Assert(RrInvalid(key.Redeem(tok[0..n], &other_port, base, RetryTokenMaxAgeNs)))
    Assert(RrInvalid(key.Redeem(tok[0..n], &other_fam, base, RetryTokenMaxAgeNs)))
    Assert(RrInvalid(key.Redeem(tok[0..n], &cli, base + RetryTokenMaxAgeNs + 1, RetryTokenMaxAgeNs)))
    Assert(RrInvalid(key.Redeem(tok[0..n], &cli, base - 1, RetryTokenMaxAgeNs)))
    Assert(RrInvalid(key.Redeem(bad[0..n], &cli, base, RetryTokenMaxAgeNs)))
    var unk: [16]u8 = [0x01; 16]
    match key.Redeem(unk[..], &cli, base, RetryTokenMaxAgeNs) {
        .NotRetry {}
        _ { Assert(false) }
    }
    Assert(key.seen_n == 0 && !key.has_floor)

    // The rightful client still redeems it, once.
    Assert(RrValid(key.Redeem(tok[0..n], &cli, base + 1, RetryTokenMaxAgeNs)))
    Assert(RrInvalid(key.Redeem(tok[0..n], &cli, base + 2, RetryTokenMaxAgeNs)))
}

test "the redeemed-token table stays bounded and still refuses every replay" (sys: &System) {
    var clk := try sim.Sim.New(sys.arena, 1)
    defer clk.Free()
    io := clk.Io()
    var key := try RetryTokenKey.New(io)
    defer key.Wipe()
    odcid := CidFromSlice(b"\xaa\xbb\xcc\xdd")
    cli := RrV4(20, 6000)
    base: i64 = 90_000_000_000
    now: i64 = base + 1_000_000_000
    total := RetryRedeemCap + 64
    var early: [64][MaxRetryTokenLen]u8 = [[0; MaxRetryTokenLen]; 64]
    var early_n: [64]int = [0; 64]
    var last: [MaxRetryTokenLen]u8 = [0; MaxRetryTokenLen]
    var last_n := 0
    for i in 0..total {
        var tok: [MaxRetryTokenLen]u8 = [0; MaxRetryTokenLen]
        n := MakeRetryToken(io, &key, &cli, &odcid, base + i64(i), mut tok[..])
        Assert(n > 0)
        Assert(RrValid(key.Redeem(tok[0..n], &cli, now, RetryTokenMaxAgeNs)))
        Assert(RrInvalid(key.Redeem(tok[0..n], &cli, now, RetryTokenMaxAgeNs)))
        Assert(key.seen_n <= RetryRedeemCap)
        if i < 64 {
            (mut early[i][0..n]).CopyFrom(tok[0..n])
            early_n[i] = n
        }
        (mut last[0..n]).CopyFrom(tok[0..n])
        last_n = n
    }
    Assert(key.seen_n == RetryRedeemCap)
    // The first 64 left the table; the floor covers them.
    Assert(key.has_floor && key.floor_ns == base + 63)
    for i in 0..64 {
        Assert(RrInvalid(key.Redeem(early[i][0..early_n[i]], &cli, now, RetryTokenMaxAgeNs)))
    }
    Assert(RrInvalid(key.Redeem(last[0..last_n], &cli, now, RetryTokenMaxAgeNs)))
    Assert(key.seen_n == RetryRedeemCap)
}

test "a Retry token issued no later than one that left the table is refused" (sys: &System) {
    var clk := try sim.Sim.New(sys.arena, 1)
    defer clk.Free()
    io := clk.Io()
    var key := try RetryTokenKey.New(io)
    defer key.Wipe()
    odcid := CidFromSlice(b"\x10\x20\x30\x40\x50\x60\x70\x80")
    cli := RrV6(3, 7000)
    base: i64 = 110_000_000_000
    now: i64 = base + 5_000_000_000

    // Issued first but presented last.
    var slow: [MaxRetryTokenLen]u8 = [0; MaxRetryTokenLen]
    slow_n := MakeRetryToken(io, &key, &cli, &odcid, base, mut slow[..])
    // Issued at the same instant as the first token to leave the table.
    var tie: [MaxRetryTokenLen]u8 = [0; MaxRetryTokenLen]
    tie_n := MakeRetryToken(io, &key, &cli, &odcid, base + 10, mut tie[..])
    Assert(slow_n > 0 && tie_n > 0)

    for i in 0..RetryRedeemCap {
        var tok: [MaxRetryTokenLen]u8 = [0; MaxRetryTokenLen]
        n := MakeRetryToken(io, &key, &cli, &odcid, base + 10 + i64(i), mut tok[..])
        Assert(RrValid(key.Redeem(tok[0..n], &cli, now, RetryTokenMaxAgeNs)))
    }
    Assert(!key.has_floor)

    // A full table and a token older than everything in it: it is valid this
    // once and is not stored; the floor rises to it instead.
    var older: [MaxRetryTokenLen]u8 = [0; MaxRetryTokenLen]
    older_n := MakeRetryToken(io, &key, &cli, &odcid, base + 5, mut older[..])
    Assert(RrValid(key.Redeem(older[0..older_n], &cli, now, RetryTokenMaxAgeNs)))
    Assert(key.has_floor && key.floor_ns == base + 5)
    Assert(RrInvalid(key.Redeem(older[0..older_n], &cli, now, RetryTokenMaxAgeNs)))
    Assert(RrInvalid(key.Redeem(slow[0..slow_n], &cli, now, RetryTokenMaxAgeNs)))

    // A newer token evicts the one issued at base + 10.
    var newer: [MaxRetryTokenLen]u8 = [0; MaxRetryTokenLen]
    newer_n := MakeRetryToken(io, &key, &cli, &odcid, base + 4_000_000_000, mut newer[..])
    Assert(RrValid(key.Redeem(newer[0..newer_n], &cli, now, RetryTokenMaxAgeNs)))
    Assert(key.floor_ns == base + 10)
    Assert(key.seen_n == RetryRedeemCap)
    // Never redeemed, but issued at the evicted token's instant: refused.
    Assert(RrInvalid(key.Redeem(tie[0..tie_n], &cli, now, RetryTokenMaxAgeNs)))
    // VerifyRetryToken still reads it as a well-formed live token.
    Assert(RrValid(VerifyRetryToken(&key, tie[0..tie_n], &cli, now, RetryTokenMaxAgeNs)))
    Assert(RrInvalid(key.Redeem(newer[0..newer_n], &cli, now, RetryTokenMaxAgeNs)))
}
