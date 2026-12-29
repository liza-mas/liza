package shellwrite

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
)

// AbsolutePath returns the native form of a path that is absolute where a tool
// call names it, and false for a relative one. On Windows the shell is Git Bash,
// whose /c/x is C:\x and whose /tmp is the user's temporary directory. Any other
// path from its root, such as /dev/null, stays without a drive: it lies in Git's
// own installation, so it is in no project.
func AbsolutePath(path string) (string, bool) {
	if runtime.GOOS == "windows" {
		path = fromGitBash(path, os.TempDir())
	}
	if !filepath.IsAbs(path) && !strings.HasPrefix(path, "/") {
		return "", false
	}
	return filepath.Clean(path), true
}

// fromGitBash replaces the mounts Git Bash always has: the drives and /tmp.
func fromGitBash(path, temp string) string {
	mount, rest, below := strings.Cut(strings.TrimPrefix(path, "/"), "/")
	switch {
	case !strings.HasPrefix(path, "/"):
		return path
	case mount == "tmp":
		mount = temp
	case len(mount) == 1 && strings.Trim(strings.ToLower(mount), "abcdefghijklmnopqrstuvwxyz") == "":
		mount, below = mount+":", true // C: alone is a directory of its own.
	default:
		return path
	}
	if below {
		return mount + "/" + rest
	}
	return mount
}
