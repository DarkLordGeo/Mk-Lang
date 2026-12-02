// Why: TestSretMayBeCaptured is the only check that an sret slot never says
// captures(none) on most targets, so its matchers must see the flag
// wherever in the slot's attribute list it sits, also past a parenthesised
// attribute such as align or dereferenceable(N), and must not take a later
// parameter's flag for the slot's.
// What: TestSretGuardLines (the matchers over written declaration,
// definition and call lines, the flag before, between and after the other
// attributes, and lines whose flag belongs to another parameter) and
// TestSretGuardEmitted (the module of sretUnit with captures(none) put into
// every sret slot at each position: every slot is caught, and the facts
// count stays).
// How: plain lines for the first; for the second, the emitted slot text is
// rewritten in place and the matchers are run over the result the way
// noSretCapture runs them.

package codegen

import (
	"strings"
	"testing"

	"mk/internal/types"
)

// TestSretGuardLines: sretCaptured catches captures(none) anywhere in an
// sret slot's attributes and nowhere else; sretFacts reads the slot's
// writable and dereferenceable(N) with other attributes between them.
func TestSretGuardLines(t *testing.T) {
	t.Parallel()
	const slot = "ptr sret([32 x i8]) noundef noalias nonnull align 8 writable dereferenceable(32)"
	caught := []string{
		"declare void @F(ptr sret([32 x i8]) captures(none) noundef align 8 writable dereferenceable(32))",
		"declare void @F(ptr sret([32 x i8]) noundef noalias nonnull align 8 captures(none) writable dereferenceable(32))",
		"declare void @F(ptr sret([32 x i8]) noundef noalias nonnull align 8 writable captures(none) dereferenceable(32))",
		"declare void @F(ptr sret([32 x i8]) noundef noalias nonnull align 8 writable dereferenceable(32) captures(none))",
		"declare void @F(ptr sret([32 x i8]) noundef noalias nonnull align 8 writable dereferenceable(32) captures(none), i64)",
		"define void @mk.main.F(" + slot + " captures(none) %0) #0 {",
		"define void @mk.main.F(ptr sret([32 x i8]) align(8) captures(none) %0, i64 %1) {",
		"  call void @F(" + slot + " captures(none) %t)",
		"  call void @F(ptr sret([32 x i8]) align 8 dereferenceable(32) captures(none) %t, i64 1)",
		"  call void (ptr, i64, ...) @F(ptr sret([24 x i8]) writable dereferenceable(24) captures(none) %t, i64 1, i64 5)",
		"  tail call preserve_nonecc void @\"mk.main.Op0$pnone\"(ptr sret([24 x i8]) noalias dereferenceable(24) captures(none) %0, i64 %1)",
	}
	for _, l := range caught {
		if !sretCaptured.MatchString(l) {
			t.Errorf("sretCaptured misses the slot's captures(none) in\n\t%s", l)
		}
	}
	clean := []string{
		"declare void @F(" + slot + ")",
		"declare void @F(" + slot + ", ptr readonly captures(none))",
		"declare void @F(" + slot + ", ptr noundef nonnull align 8 dereferenceable(16) readonly captures(none))",
		"define void @mk.main.F(" + slot + " %0, ptr noundef nonnull noalias align 8 dereferenceable(32) readonly captures(none) %1) {",
		"  call void @F(" + slot + " %t, ptr dereferenceable(16) readonly captures(none) %s)",
		"  call void @F(ptr sret([32 x i8]) align 8 %t, ptr captures(none) @g)",
		"  call void @llvm.memcpy.p0.p0.i64(ptr captures(none) %a, ptr captures(none) %b, i64 32, i1 false)",
	}
	for _, l := range clean {
		if sretCaptured.MatchString(l) {
			t.Errorf("sretCaptured takes another parameter's captures(none) for the slot's in\n\t%s", l)
		}
	}

	facts := []struct {
		line string
		n    int
	}{
		{"declare void @F(" + slot + ")", 1},
		{"declare void @F(ptr sret([32 x i8]) noundef noalias nonnull align 8 writable captures(none) dereferenceable(32))", 1},
		{"declare void @F(ptr sret([32 x i8]) noundef align 8 writable nonnull dereferenceable(32) captures(none))", 1},
		{"  call void @F(" + slot + " %t, " + slot + " %u)", 2},
		{"declare void @F(ptr sret([32 x i8]) noundef align 8)", 0},
		{"declare void @F(ptr sret([32 x i8]) noundef align 8, ptr writable dereferenceable(32))", 0},
		{"define void @mk.main.F(ptr sret([32 x i8]) align 8 %0, ptr writable dereferenceable(32) %1) {", 0},
	}
	for _, c := range facts {
		if got := len(sretFacts.FindAllStringSubmatch(c.line, -1)); got != c.n {
			t.Errorf("sretFacts finds %d slots with their facts, want %d, in\n\t%s", got, c.n, c.line)
		}
	}
	if m := sretFacts.FindStringSubmatch("declare void @F(ptr sret([32 x i8]) writable align 8 dereferenceable(24))"); m == nil || m[1] != "32" || m[2] != "24" {
		t.Errorf("sretFacts reads %q from a slot of 32 bytes said to be dereferenceable(24)", m)
	}
}

// TestSretGuardEmitted: in the module sretUnit lowers to, captures(none)
// put into every sret slot before, between or after its other attributes
// is caught on every slot, and the slots still count as keeping their
// writable and dereferenceable facts.
func TestSretGuardEmitted(t *testing.T) {
	t.Parallel()
	for _, target := range types.Targets() {
		t.Run(target.Name, func(t *testing.T) {
			e := newTestEnv()
			ll := emit(t, e, sretUnit(e), target, types.Release)
			const from = "sret([32 x i8]) noundef noalias nonnull align 8 writable dereferenceable(32)"
			n := strings.Count(ll, from)
			if n < 4 {
				t.Fatalf("%d sret slots in the emitted text %q, want at least 4:\n%s", n, from, ll)
			}
			if c := len(sretFacts.FindAllString(ll, -1)); c < n {
				t.Fatalf("sretFacts counts %d of the %d unchanged slots", c, n)
			}
			for _, to := range []string{
				"sret([32 x i8]) captures(none) noundef noalias nonnull align 8 writable dereferenceable(32)",
				"sret([32 x i8]) noundef noalias nonnull align 8 captures(none) writable dereferenceable(32)",
				"sret([32 x i8]) noundef noalias nonnull align 8 writable captures(none) dereferenceable(32)",
				"sret([32 x i8]) noundef noalias nonnull align 8 writable dereferenceable(32) captures(none)",
			} {
				mut := strings.ReplaceAll(ll, from, to)
				if got := len(sretCaptured.FindAllString(mut, -1)); got != n {
					t.Errorf("with %q, sretCaptured catches %d of the %d slots", to, got, n)
				}
				if got := len(sretFacts.FindAllString(mut, -1)); got < n {
					t.Errorf("with %q, sretFacts counts %d of the %d slots", to, got, n)
				}
			}
		})
	}
}
