// Why: a C record may be aligned over 8 bytes (`_Alignas(16)` on a member,
// `__attribute__((aligned(32)))` on the record), and Mk's `align(n)
// struct` states that alignment, so such a record binds with its layout
// instead of only behind a pointer.
// What: alignable, whether Mk can declare a struct with a record's
// alignment and size; structHead, the `struct`, `align(n) struct` or
// packed head of a bound struct; overAligned, the reason such a record
// does not cross a call by value.
// How: Mk's align(n) takes a power of two from 1 to 65,536 and rounds the
// size up to it; a record's size in C is always a multiple of its
// alignment, so the two agree whenever n is in range.

package cimport

import "fmt"

// maxAlign is the largest alignment Mk's `align(n) struct` takes.
const maxAlign = 65536

// alignable reports whether a Mk struct can have l's alignment and size:
// the alignment is a power of two up to maxAlign and divides the size.
func alignable(l *recLayout) bool {
	a := l.align
	return a >= 1 && a <= maxAlign && a&(a-1) == 0 && l.size%a == 0
}

// structHead is the head of a bound struct: packed(pack) (0 for none, 1
// for `packed`), else `align(n)` when the record's alignment n is over
// the natural alignment of its Mk fields.
func structHead(pack, raise int64, name string) string {
	switch {
	case pack == 1:
		return "export packed struct " + name + " {\n"
	case pack > 1:
		return fmt.Sprintf("export packed(%d) struct %s {\n", pack, name)
	case raise > 0:
		return fmt.Sprintf("export align(%d) struct %s {\n", raise, name)
	}
	return "export struct " + name + " {\n"
}

// overAligned is why a record of alignment over 8 does not cross a call
// by value through the binding: where each target's C convention places
// such an argument (an even register pair, a realigned stack slot, a copy
// of that alignment passed by address) is not one Mk's by-value passing
// is known to match. A pointer to it crosses.
const overAligned = "over-aligned record, by value"
