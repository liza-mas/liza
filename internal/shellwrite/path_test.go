package shellwrite

import (
	"path/filepath"
	"testing"
)

func TestFromGitBash(t *testing.T) {
	t.Parallel()
	for path, want := range map[string]string{
		"/c/repo/a.go":   "c:/repo/a.go",
		"/D/repo":        "D:/repo",
		"/c":             "c:/",
		"/c/":            "c:/",
		"/tmp":           `C:\Temp`,
		"/tmp/notes.md":  `C:\Temp/notes.md`,
		"/tmpfile":       "/tmpfile",
		"/dev/null":      "/dev/null",
		"/":              "/",
		"//server/share": "//server/share",
		"/1/a":           "/1/a",
		"c/a.go":         "c/a.go",
		"tmp/a.go":       "tmp/a.go",
		`C:\repo\a.go`:   `C:\repo\a.go`,
		"":               "",
	} {
		if got := fromGitBash(path, `C:\Temp`); got != want {
			t.Errorf("fromGitBash(%q) = %q, want %q", path, got, want)
		}
	}
}

// A path from the shell's root is never taken for one below the directory.
func TestAbsolutePath(t *testing.T) {
	t.Parallel()
	native := filepath.Join(t.TempDir(), "a.go")
	for path, want := range map[string]string{
		native: native, filepath.ToSlash(native): native,
		"/dev/null": filepath.FromSlash("/dev/null"), "/usr/../etc/x": filepath.FromSlash("/etc/x"),
		"a.go": "", "../a.go": "", "": "",
	} {
		if got, ok := AbsolutePath(path); got != want || ok != (want != "") {
			t.Errorf("AbsolutePath(%q) = %q, %v, want %q", path, got, ok, want)
		}
	}
}
