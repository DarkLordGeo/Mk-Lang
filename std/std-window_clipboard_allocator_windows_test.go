// Why: equal text alone does not prove clipboard reads use the caller's allocator.
// What: TestWindow_ClipboardReadChecksAllocatorAndText checks the fixture rejects
// a read that returns static text and a read that allocates but returns wrong text.
// How: run the clipboard block against each changed getter in a private std copy.

package std

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestWindow_ClipboardReadChecksAllocatorAndText(t *testing.T) {
	root := t.TempDir()
	stdDir := copyStd(t, root, nil)
	path := filepath.Join(stdDir, "window", "window.mk")
	src, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name, before, after, want string
	}{
		{
			name:   "static text",
			before: "out_p := a.Bytes(n, 1)",
			after:  "if n == 5 { return \"mk-hr\" }\n        out_p := a.Bytes(n, 1)",
			want:   "clipboard read did not allocate through the caller",
		},
		{
			name:   "wrong allocated text",
			before: "return raw.Str(out_p, n)",
			after:  "if n == 5 { dst[0] = 120 }\n        return raw.Str(out_p, n)",
			want:   "clipboard read returned unexpected text",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if strings.Count(string(src), tc.before) != 1 {
				t.Fatalf("expected one clipboard getter line %q", tc.before)
			}
			changed := strings.Replace(string(src), tc.before, tc.after, 1)
			if err := os.WriteFile(path, []byte(changed), 0o644); err != nil {
				t.Fatal(err)
			}
			out, status := mkCmd(t, root, stdDir, "test", "--std=std.window", "-run",
				"clipboard read calls the caller's allocator", "-j", "2", "--timeout", "45s", "--show-output")
			if status == 0 && strings.Contains(out, "skip: ") {
				t.Skipf("requires an unchanged Windows clipboard:\n%s", out)
			}
			if status == 0 || !strings.Contains(out, "0 passed, 1 failed") || !strings.Contains(out, tc.want) {
				t.Fatalf("clipboard block (exit %d) must fail with %q:\n%s", status, tc.want, out)
			}
		})
	}
}
