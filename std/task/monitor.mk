// Why: synchronous C extern calls run on their carrier's system stack and block
// the carrier thread until they return, which can starve sibling runnable
// tasks or due timers when all started carriers (or MK_CARRIERS=1) block at
// once.
//
// What: the lightweight stuck-carrier monitor (MonitorEnsure, MonitorStop,
// MonitorMain) and temporary stand-in carriers (SpawnStandIn, StandInMain,
// StandInRun, StandInFind).
//
// How: MonitorEnsure starts one background monitor thread on the first
// SystemStack entry. The monitor wakes every 2 ms while any carrier is busy or
// in an extern call (sleeping indefinitely when all carriers are idle). When a
// carrier stays on the same dispatch sequence (sched_seq odd bit set) across
// StuckTicks checks while runnable work, due timers, or pending I/O wait, the
// monitor wakes an idle carrier, starts an unstarted one below want, or spawns
// a temporary stand-in carrier at an index >= want so shared queues, due
// timers, and poll completions keep draining. Stand-ins route any readies to
// GlobalPush and timers to C0's heap, linger briefly until stuck extern calls
// finish, and are joined by the monitor once done.

import std.core
import std.raw
import std.rt
import std.sys

const MonitorTickNs: i64 = 2_000_000
const StuckTicks: u32 = 2
const MaxStandIns: int = 16
const StandInLingerNs: i64 = 4_000_000

// MonitorEnsure starts the stuck-carrier monitor thread on the first user
// extern call and wakes it if it went to sleep while all carriers were idle.
MonitorEnsure() {
    st := TS()
    if raw.IsNull(st) || !rt.UsesTasks() {
        return
    }
    unsafe "the TaskState page Start mapped, which lives until exit" {
        // Edge: StopLibrary stores stopping/mon_stop before joining the monitor.
        if (*st).stopping.Load() != 0 || (*st).mon_stop.Load() != 0 {
            return
        }
        // Edge: Cas(0, 1) admits at most one thread to start MonitorMain;
        // mon_thr publishes its handle before MonitorStop joins it.
        if (*st).mon_started.Load() == 0 && (*st).mon_started.Cas(0, 1) {
            r := sys.ThreadStartJoin(MonitorMain, raw.Null[u8](), 256 << 10)
            if r.err == core.SysErr.None {
                (*st).mon_thr.Store(r.value)
            } else {
                (*st).mon_started.Store(0)
            }
            return
        }
        // Edge: Dekker pair with MonitorMain's mon_sleep Store(1) + recheck.
        if (*st).mon_sleep.Load() != 0 && (*st).mon_sleep.Cas(1, 0) {
            sys.SemPost(&(*st).mon_sem, 1)
        }
    }
}

// MonitorStop stops the monitor thread and joins all active stand-in carriers
// (StopLibrary).
MonitorStop() {
    st := TS()
    if raw.IsNull(st) {
        return
    }
    unsafe "the TaskState page Start mapped" {
        // Edge: reads mon_started/mon_thr published by MonitorEnsure, and
        // orders mon_stop before MonitorMain exits and sets mon_exited.
        if (*st).mon_started.Load() == 0 {
            return
        }
        (*st).mon_stop.Store(1)
        sys.SemPost(&(*st).mon_sem, 1)
        for (*st).mon_exited.Load() == 0 {
            sys.ThreadYield()
        }
        // Edge: MonitorEnsure stores mon_thr before MonitorMain can exit.
        h := (*st).mon_thr.Load()
        if h != 0 {
            sys.ThreadJoin(h)
        }
    }
}

// AnyExternNow reports whether any shared carrier or active stand-in is
// currently inside a SystemStack C extern call.
AnyExternNow(st: *TaskState): bool {
    n := int(ScanCarriers())
    unsafe "carrier records of started carriers and active stand-ins" {
        // Edge: SystemStack stores in_extern before entering C and MonitorMain
        // rechecks after mon_sleep.
        for i in 0..n {
            if (*CarrierAt(i)).in_extern.Load() != 0 {
                return true
            }
        }
        // Edge: stand_in_slot is published before ThreadStartJoin.
        for k in 0..MaxStandIns {
            slot := (*st).stand_in_slot[k]
            if slot != 0 && (*CarrierAt(int(slot))).in_extern.Load() != 0 {
                return true
            }
        }
    }
    return false
}

// ReapStandIns joins finished stand-in carrier threads and releases their
// carrier records back to pinused. If wait is true, waits for every active
// stand-in to exit first.
ReapStandIns(st: *TaskState, wait: bool) {
    unsafe "the TaskState page; MonitorMain is the sole starter and reaper of stand-ins" {
        for k in 0..MaxStandIns {
            slot := (*st).stand_in_slot[k]
            if slot == 0 {
                continue
            }
            if wait {
                // Edge: StandInMain stores stand_in_done[k]=1 after flushing slots and rt bounds.
                for (*st).stand_in_done[k].Load() == 0 {
                    sys.ThreadYield()
                }
            }
            // Edge: pairs with StandInMain's stand_in_done[k].Store(1) at exit.
            if (*st).stand_in_done[k].Load() != 0 {
                thr := (*st).stand_in_thr[k]
                if thr != 0 {
                    sys.ThreadJoin(thr)
                }
                idx := int(slot)
                rt.Lock(&(*st).pinlock)
                (*st).pinused[idx / 64] &= ~(u64(1) << Trunc[u64](idx % 64))
                rt.Unlock(&(*st).pinlock)
                (*st).stand_in_slot[k] = 0
                (*st).stand_in_thr[k] = 0
                // Edge: cleared before reusing slot k; none for stand_in_live leak counter.
                (*st).stand_in_done[k].Store(0)
                _ = (*st).stand_in_live.Add(0xFFFF_FFFF)
            }
        }
    }
}

// SpawnStandIn claims a carrier record at index >= want and starts a temporary
// stand-in carrier thread to keep runnable tasks and timers moving while normal
// carriers are stuck in synchronous extern calls.
SpawnStandIn(st: *TaskState) {
    unsafe "the TaskState page; carrier records past want are claimed under pinlock" {
        var slot_k := -1
        for k in 0..MaxStandIns {
            if (*st).stand_in_slot[k] == 0 {
                slot_k = k
                break
            }
        }
        if slot_k < 0 {
            return
        }
        rt.Lock(&(*st).pinlock)
        // Edge: pinlock orders want and pinused against StartCarrier and PinClaim.
        w := int((*st).want.Load())
        var idx := -1
        var m := MaxCarriers - 1
        for m >= w && m >= 1 {
            if ((*st).pinused[m / 64] >> Trunc[u64](m % 64)) & 1 == 0 {
                idx = m
                break
            }
            m -= 1
        }
        if idx < 0 {
            rt.Unlock(&(*st).pinlock)
            return
        }
        (*st).pinused[idx / 64] |= u64(1) << Trunc[u64](idx % 64)
        rt.Unlock(&(*st).pinlock)
        size := SizeOf[Carrier]()
        lo := (idx * size) / 4096 * 4096
        hi := ((idx + 1) * size + 4095) / 4096 * 4096
        base := raw.PtrCast[Carrier, u8]((*st).carriers)
        ok := if Target.os == Os.Linux { sys.CommitStack(raw.Offset(base, lo), hi - lo) } else { sys.Commit(raw.Offset(base, lo), hi - lo) }
        if !ok {
            rt.Lock(&(*st).pinlock)
            (*st).pinused[idx / 64] &= ~(u64(1) << Trunc[u64](idx % 64))
            rt.Unlock(&(*st).pinlock)
            return
        }
        c := CarrierAt(idx)
        (*c).index = Trunc[u32](idx)
        (*c).home = raw.Null[Carrier]()
        (*c).stand_in = Trunc[u32](slot_k + 1)
        (*c).spinning = false
        (*c).current = raw.Null[Task]()
        (*c).tick = 0
        (*c).coop_budget = CoopBudget
        // Edge: before sys.ThreadStartJoin launches StandInMain (thread-start edge).
        (*c).coop_yield.Store(0)
        (*c).in_extern.Store(0)
        (*c).sched_seq.Store(0)
        (*c).rng = (Trunc[u64](idx) + 1) *% 0x9E37_79B9_7F4A_7C15 | 1
        (*c).tnext.Store(Trunc[u64](MaxDeadline))
        (*st).stand_in_done[slot_k].Store(0)
        (*st).stand_in_thr[slot_k] = 0
        (*st).stand_in_slot[slot_k] = Trunc[u32](idx)
        // Edge: none; stand-in thread count for leak tests.
        _ = (*st).stand_in_live.Add(1)
        r := sys.ThreadStartJoin(StandInMain, raw.PtrCast[Carrier, u8](c), CarrierStackBytes())
        if r.err == core.SysErr.None {
            (*st).stand_in_thr[slot_k] = r.value
        } else {
            // Edge: roll back stand_in_live count before freeing record.
            _ = (*st).stand_in_live.Add(0xFFFF_FFFF)
            (*st).stand_in_slot[slot_k] = 0
            rt.Lock(&(*st).pinlock)
            (*st).pinused[idx / 64] &= ~(u64(1) << Trunc[u64](idx % 64))
            rt.Unlock(&(*st).pinlock)
        }
    }
}

// StandInFind searches shared work sources for a stand-in carrier: other
// carriers' due timers, poller completions, the global queue, and stealing
// from started shared carriers (including single-carrier C0).
StandInFind(c: *Carrier): *Task {
    _ = FireOthers(c)
    _ = PollNow(c)
    g := GlobalPop(c, 1)
    if !raw.IsNull(g) {
        return g
    }
    return StealRounds(c)
}

// StandInRun is the temporary stand-in carrier scheduler loop. It drains
// runnable tasks and due timers while shared carriers remain blocked in extern
// calls, then returns once work is quiet past a short linger.
StandInRun(c: *Carrier) {
    st := TS()
    var idle_from: i64 = 0
    for {
        unsafe "the TaskState page" {
            // Edge: MonitorStop stores mon_stop before posting mon_sem.
            if (*st).mon_stop.Load() != 0 {
                return
            }
        }
        t := StandInFind(c)
        if !raw.IsNull(t) {
            idle_from = 0
            unsafe "t is runnable, its context saved, and now owned by c" {
                h := HeaderOf(t)
                (*c).current = t
                (*c).coop_budget = CoopBudget
                // Edge: none; sched_seq odd/even counter + state.Swap one-resume invariant.
                _ = (*c).sched_seq.Add(1)
                (*t).carrier = c
                if (*t).state.Swap(TaskRunning) != TaskRunnable {
                    rt.Fatal("scheduler: switched to a task that is not runnable")
                }
                (*h).carrier = Trunc[u16]((*c).index)
                rt.SetCarrierSlot(int((*c).index), h)
                Switch(raw.Of(&(*c).sys_ctx), raw.Of(&(*t).ctx))
                // Edge: none; progress counter back to even on task exit/switch.
                _ = (*c).sched_seq.Add(1)
                rt.SetCarrierSlot(int((*c).index), raw.Null[rt.SlotHeader]())
                cur := (*c).current
                (*HeaderOf(cur)).carrier = rt.NoCarrier
                (*c).current = raw.Null[Task]()
            }
            RunAfter(c)
            continue
        }
        unsafe "the TaskState page" {
            // Edge: AnyExternNow/npending hint whether shared carriers are still blocked.
            stay := AnyExternNow(st) || AnyWork() || (*st).npending.Load() != 0
            if stay {
                idle_from = 0
            } else {
                now := sys.Now()
                if idle_from == 0 {
                    idle_from = now
                } else if now - idle_from >= StandInLingerNs {
                    return
                }
            }
        }
        sys.SleepNanos(1_000_000)
    }
}

// StandInMain runs on a stand-in carrier thread until StandInRun finishes.
StandInMain(p: *u8) {
    st := TS()
    unsafe "p is the stand-in carrier record initialized by SpawnStandIn" {
        c := raw.PtrCast[u8, Carrier](p)
        CarrierStack(c)
        StandInRun(c)
        FlushSlots(c, int((*c).slot_count))
        rt.AbandonCarrier(int((*c).index))
        rt.UnbindCarrierThread(int((*c).index))
        rt.ClearSysStack(int((*c).index))
        k := int((*c).stand_in) - 1
        // Edge: published after FlushSlots and ClearSysStack so ReapStandIns may join safely.
        (*st).stand_in_done[k].Store(1)
    }
}

// MonitorMain watches started carriers for blocked synchronous extern calls or
// stalled slices while runnable work or due timers sit waiting, waking idle
// carriers or spawning stand-in carriers until work clears or stop is ordered.
MonitorMain(arg: *u8) {
    st := TS()
    var prev_seq: [MaxCarriers]u32 = [0; MaxCarriers]
    var stuck_ticks: [MaxCarriers]u32 = [0; MaxCarriers]
    unsafe "the TaskState page Start mapped, which lives until exit" {
        // Edge: MonitorStop sets mon_stop=1 and posts mon_sem to exit cleanly.
        for (*st).mon_stop.Load() == 0 {
            ReapStandIns(st, false)
            n := int(ScanCarriers())
            var any_extern := false
            var stuck_extern := 0
            var free_shared := 0
            for i in 0..n {
                c := CarrierAt(i)
                // Edge: sched_seq and in_extern are hints sampled every 2 ms tick.
                seq := (*c).sched_seq.Load()
                in_ext := (*c).in_extern.Load() != 0
                if in_ext {
                    any_extern = true
                }
                if (seq & 1) != 0 && seq == prev_seq[i] {
                    stuck_ticks[i] += 1
                } else {
                    prev_seq[i] = seq
                    stuck_ticks[i] = 0
                }
                if in_ext && stuck_ticks[i] >= StuckTicks {
                    stuck_extern += 1
                } else if !in_ext {
                    free_shared += 1
                }
            }
            var free_standin := 0
            for k in 0..MaxStandIns {
                slot := (*st).stand_in_slot[k]
                // Edge: pairs with StandInMain's stand_in_done[k].Store(1).
                if slot == 0 || (*st).stand_in_done[k].Load() != 0 {
                    continue
                }
                idx := int(slot)
                c := CarrierAt(idx)
                // Edge: sched_seq and in_extern are sampled hints on live stand-ins.
                seq := (*c).sched_seq.Load()
                in_ext := (*c).in_extern.Load() != 0
                if in_ext {
                    any_extern = true
                }
                if (seq & 1) != 0 && seq == prev_seq[idx] {
                    stuck_ticks[idx] += 1
                } else {
                    prev_seq[idx] = seq
                    stuck_ticks[idx] = 0
                }
                if !(in_ext && stuck_ticks[idx] >= StuckTicks) {
                    free_standin += 1
                }
            }
            ed := Earliest()
            has_timer := ed != MaxDeadline && ed <= sys.Now()
            // Edge: none; npending/nidle/AnyWork sample whether work sits waiting.
            has_work := AnyWork() || has_timer || ((*st).npending.Load() != 0 && (*st).nidle.Load() == 0)
            if has_work {
                // Signal cooperative yield on any running non-extern carrier whose
                // slice hasn't yielded past StuckTicks.
                for i in 0..n {
                    c := CarrierAt(i)
                    // Edge: cooperative yield hint on stalled non-extern slice.
                    if (prev_seq[i] & 1) != 0 && (*c).in_extern.Load() == 0 && stuck_ticks[i] >= StuckTicks {
                        (*c).coop_yield.Store(1)
                    }
                }
                if stuck_extern > 0 {
                    // Edge: wake/start protocol reads nidle/waking/ncarriers/want as in WakeOne.
                    if (*st).nidle.Load() > 0 {
                        if (*st).waking.Cas(0, 1) {
                            sys.PollWake()
                        }
                    } else if (*st).ncarriers.Load() < (*st).want.Load() && (*st).nspinning.Cas(0, 1) {
                        StartCarrier()
                    } else if free_shared == 0 && free_standin == 0 {
                        SpawnStandIn(st)
                    }
                }
            }
            // Edge: MonitorStop orders mon_stop before posting mon_sem.
            if (*st).mon_stop.Load() != 0 {
                break
            }
            // Edge: Dekker pair with Found/MonitorEnsure/SystemStack around mon_sleep.
            if any_extern || (*st).nidle.Load() < Trunc[u32](n) || (*st).stand_in_live.Load() != 0 ||
                (*st).npending.Load() != 0 || has_work {
                _ = sys.SemWait(&(*st).mon_sem, MonitorTickNs)
            } else {
                // Edge: sleep gate stored before rechecking AnyExternNow/nidle/stand_in_live/mon_stop.
                (*st).mon_sleep.Store(1)
                if AnyExternNow(st) || (*st).nidle.Load() < ScanCarriers() || (*st).stand_in_live.Load() != 0 ||
                    (*st).mon_stop.Load() != 0 {
                    _ = (*st).mon_sleep.Cas(1, 0)
                    _ = sys.SemWait(&(*st).mon_sem, MonitorTickNs)
                } else {
                    _ = sys.SemWait(&(*st).mon_sem, -1)
                    // Edge: none; sleep gate reset on wakeup.
                    (*st).mon_sleep.Store(0)
                }
            }
        }
        ReapStandIns(st, true)
        // Edge: signals MonitorStop that MonitorMain and all stand-ins have exited.
        (*st).mon_exited.Store(1)
    }
}
