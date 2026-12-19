package worktree

import (
	"fmt"
	"path/filepath"
	"regexp"
)

const (
	// branchPrefix namespaces session branches.
	branchPrefix = "github.com/ibro-3/amux/"
	// maxNameLen bounds session names (also used for the worktree dir).
	maxNameLen = 32
)

var nameRE = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,31}$`)

// ValidateName checks a session name for use as a branch suffix and a
// directory component. Only lowercase letters, digits and dashes are allowed.
func ValidateName(name string) error {
	if !nameRE.MatchString(name) {
		return fmt.Errorf("worktree: invalid session name %q (want lowercase letters, digits and dashes, max %d)", name, maxNameLen)
	}
	return nil
}

// Path returns the worktree directory for a session: a sibling of the repo
// root under <repo>.worktrees/<name>.
func Path(repoRoot, name string) string {
	return filepath.Join(filepath.Dir(repoRoot), filepath.Base(repoRoot)+".worktrees", name)
}

// Branch returns the git branch name for a session.
func Branch(name string) string { return branchPrefix + name }
