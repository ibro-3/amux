package daemon

import (
	"os"
	"testing"
)

// tempDir is t.TempDir plus an explicit RemoveAll cleanup that runs before
// the automatic one, so daemon state files never fail cleanup.
func tempDir(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	t.Cleanup(func() { os.RemoveAll(dir) })
	return dir
}
