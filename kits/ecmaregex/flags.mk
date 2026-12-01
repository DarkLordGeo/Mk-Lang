// Why: callers need explicit RegExp flags, structured syntax/budget errors,
// capture spans, and result values across UTF-16 and WTF-8 APIs.
//
// What: Flags, ParseFlags, Error types, Span, NamedSpan, Match, and DefaultStepBudget.
//
// How: bitflags parsed into a Flags struct with ECMA-262 duplicate/conflict checks,
// and Match helpers mapping UTF-16 spans onto slices and WTF-8 byte offsets.

import std.text.wtf8

/// DefaultStepBudget caps VM backtracking steps before failing with StepBudgetExceeded.
export const DefaultStepBudget: int = 1_000_000

/// MaxPatternDepth bounds nested groups and recursive lookaround parsing.
const MaxPatternDepth: int = 128

/// InvalidPattern reports an ECMA-262 RegExp syntax or flag error at UTF-16 unit index at.
export error InvalidPattern(reason: str, at: int)

/// StepBudgetExceeded reports that backtracking exhausted the caller's step budget.
export error StepBudgetExceeded

/// Error covers RegExp compilation and execution failures.
export type Error = InvalidPattern | StepBudgetExceeded | OutOfMemory

/// Flags describes ECMA-262 RegExp flags (g, i, m, s, u, v, y, d).
export struct Flags {
    export global: bool
    export ignore_case: bool
    export multiline: bool
    export dot_all: bool
    export unicode: bool
    export unicode_sets: bool
    export sticky: bool
    export has_indices: bool
}

/// IsUnicode returns true when either u or v is active.
export Flags.IsUnicode(&self): bool {
    return self.unicode || self.unicode_sets
}

/// ParseFlags validates an ECMA-262 flag string ("dgimsuvy"), rejecting unknown,
/// duplicate, or conflicting u+v flags.
export ParseFlags(flags: str): Error!Flags {
    var f := Flags(
        global: false,
        ignore_case: false,
        multiline: false,
        dot_all: false,
        unicode: false,
        unicode_sets: false,
        sticky: false,
        has_indices: false,
    )
    b := flags.AsBytes()
    for i, ch in b {
        if ch == b'g' {
            if f.global {
                fail InvalidPattern(reason: "duplicate 'g' flag", at: i)
            }
            f.global = true
        } else if ch == b'i' {
            if f.ignore_case {
                fail InvalidPattern(reason: "duplicate 'i' flag", at: i)
            }
            f.ignore_case = true
        } else if ch == b'm' {
            if f.multiline {
                fail InvalidPattern(reason: "duplicate 'm' flag", at: i)
            }
            f.multiline = true
        } else if ch == b's' {
            if f.dot_all {
                fail InvalidPattern(reason: "duplicate 's' flag", at: i)
            }
            f.dot_all = true
        } else if ch == b'u' {
            if f.unicode {
                fail InvalidPattern(reason: "duplicate 'u' flag", at: i)
            }
            if f.unicode_sets {
                fail InvalidPattern(reason: "'u' and 'v' flags cannot both be set", at: i)
            }
            f.unicode = true
        } else if ch == b'v' {
            if f.unicode_sets {
                fail InvalidPattern(reason: "duplicate 'v' flag", at: i)
            }
            if f.unicode {
                fail InvalidPattern(reason: "'u' and 'v' flags cannot both be set", at: i)
            }
            f.unicode_sets = true
        } else if ch == b'y' {
            if f.sticky {
                fail InvalidPattern(reason: "duplicate 'y' flag", at: i)
            }
            f.sticky = true
        } else if ch == b'd' {
            if f.has_indices {
                fail InvalidPattern(reason: "duplicate 'd' flag", at: i)
            }
            f.has_indices = true
        } else {
            fail InvalidPattern(reason: "invalid RegExp flag", at: i)
        }
    }
    return f
}

/// Span marks a half-open range [start, end) in UTF-16 code units; valid is false
/// for an unmatched optional capturing group.
export struct Span {
    export start: int
    export end: int
    export valid: bool
}

/// NamedSpan associates a named capture group's name with its matched UTF-16 Span.
export struct NamedSpan {
    export name: str
    export span: Span
}

/// Match holds the full match span, numbered capture groups, named captures,
/// and next_index (following ECMA-262 AdvanceStringIndex for g/y loops).
export plain view struct Match {
    export start: int
    export end: int
    export byte_start: int
    export byte_end: int
    export next_index: int
    export steps_used: int
    export captures: []Span
    export groups: []NamedSpan
}

/// Group returns capture group index (0 = full match, 1.. = captures) if matched.
export Match.Group(&self, index: int): ?Span {
    if index < 0 || index >= self.captures.Len() {
        return none
    }
    s := self.captures[index]
    if !s.valid {
        return none
    }
    return some(s)
}

/// Named returns the Span for a named capturing group if present and matched.
export Match.Named(&self, name: str): ?Span {
    for g in self.groups {
        if g.name == name && g.span.valid {
            return some(g.span)
        }
    }
    return none
}

/// CaptureUtf16 returns the UTF-16 subslice matched by capture group index, or none.
export Match.CaptureUtf16(&self, units: []u16, index: int): ?[]u16 from units {
    if sp := self.Group(index) {
        if sp.start >= 0 && sp.end <= units.Len() && sp.start <= sp.end {
            return some(units[sp.start..sp.end])
        }
    }
    return none
}

/// CaptureWtf8 encodes capture group index from units into WTF-8, or returns none
/// if the group did not participate in the match.
export Match.CaptureWtf8(&self, a: &Arena, units: []u16, index: int): OutOfMemory!?wtf8.Wtf8 from a {
    if sl := self.CaptureUtf16(units, index) {
        w := try wtf8.FromUtf16(a, sl)
        return some(w)
    }
    return none
}

/// NamedWtf8 encodes the named capture group from units into WTF-8, or returns none.
export Match.NamedWtf8(&self, a: &Arena, units: []u16, name: str): OutOfMemory!?wtf8.Wtf8 from a {
    if sp := self.Named(name) {
        if sp.start >= 0 && sp.end <= units.Len() && sp.start <= sp.end {
            w := try wtf8.FromUtf16(a, units[sp.start..sp.end])
            return some(w)
        }
    }
    return none
}

/// SliceWtf8 returns the full matched substring as WTF-8 from input.
export Match.SliceWtf8(&self, input: wtf8.Wtf8): wtf8.Wtf8 from input {
    raw_bytes := input.AsBytes()
    if self.byte_start < 0 || self.byte_end > raw_bytes.Len() || self.byte_start > self.byte_end {
        return wtf8.Wtf8.FromStr("")
    }
    return wtf8.Wtf8.From(raw_bytes[self.byte_start..self.byte_end]).Must()
}
