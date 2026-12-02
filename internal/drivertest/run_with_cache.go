// Why: checks need a cache that leaves no residue in source directories.
// What: RunWithCache, shared by packages' TestMain functions.
// How: honor MK_CACHE, create a temporary cache only when needed, and
// keep the reusable std seeds in a separate temporary directory.

package drivertest

import (
	"fmt"
	"os"
	"testing"
)

var testSeedRoot string

// RunWithCache runs m with a shared MK_CACHE and a private std seed root.
// It removes only the directories it creates and returns m's exit code.
func RunWithCache(m *testing.M) int {
	if os.Getenv("MK_CACHE") == "" {
		dir, err := os.MkdirTemp("", "mk-driver-test-cache-")
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			return 1
		}
		defer os.RemoveAll(dir)
		if err := os.Setenv("MK_CACHE", dir); err != nil {
			fmt.Fprintln(os.Stderr, err)
			return 1
		}
	}
	seedDir, err := os.MkdirTemp("", "mk-driver-test-seeds-")
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	defer os.RemoveAll(seedDir)
	testSeedRoot = seedDir
	return m.Run()
}
