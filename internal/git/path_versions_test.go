package git

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/liza-mas/liza/internal/testhelpers"
)

// The version of a working file is the one git add would store, so it can be
// compared with an index entry or a commit made of it later.
func TestLayerVersionsMatchWhatGitStores(t *testing.T) {
	t.Parallel()
	for _, fileMode := range []string{"true", "false"} {
		t.Run("core.fileMode="+fileMode, func(t *testing.T) {
			t.Parallel()
			dir := t.TempDir()
			odd := "new\n\"odd\""
			if runtime.GOOS == "windows" {
				odd = "new 'odd'" // Windows allows neither a newline nor a quote.
			}
			run := func(args ...string) string { t.Helper(); return testhelpers.MustGit(t, dir, args...) }
			write := func(name, content string, mode os.FileMode) {
				t.Helper()
				path := filepath.Join(dir, name)
				if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(path, []byte(content), mode); err != nil {
					t.Fatal(err)
				}
				if err := os.Chmod(path, mode); err != nil {
					t.Fatal(err)
				}
			}
			run("init", "-q")
			run("config", "user.email", "test@example.com")
			run("config", "user.name", "Test")
			run("config", "core.safecrlf", "false")
			write(".gitattributes", "*.crlf text eol=lf\n", 0o644)
			for _, name := range []string{"clean", "edited", "deleted", "dir/replaced"} {
				write(name, "original\n", 0o644)
			}
			write("script", "original\n", 0o755)
			run("add", "-A")
			run("commit", "-q", "-m", "base")
			run("config", "core.fileMode", fileMode)

			write("edited", "changed\n", 0o755)
			write("script", "changed\n", 0o755)
			write("new.crlf", "a\r\nb\r\n", 0o644)
			write(odd, "x\n", 0o644)
			for _, name := range []string{"deleted", "dir/replaced", "dir"} {
				if err := os.Remove(filepath.Join(dir, name)); err != nil {
					t.Fatal(err)
				}
			}
			write("dir", "a file now\n", 0o644)
			if err := os.Symlink("edited", filepath.Join(dir, "link")); err != nil {
				t.Fatal(err)
			}
			paths := []string{"clean", "edited", "script", "deleted", "dir/replaced", "dir", "new.crlf", odd, "link"}
			g := New(dir)
			layers, err := g.LayerVersions(dir, paths)
			if err != nil {
				t.Fatal(err)
			}
			head, err := g.TreeVersions(dir, "HEAD", paths)
			if err != nil {
				t.Fatal(err)
			}

			run("add", "-A")
			stored, err := g.IndexVersions(dir, paths)
			if err != nil {
				t.Fatal(err)
			}
			for _, path := range paths {
				versions := layers[path]
				if versions[0] != head[path] || versions[len(versions)-1] != stored[path] {
					t.Errorf("%q: versions %v, want HEAD's %s first and %s last", path, versions, head[path], stored[path])
				}
				if changed := path != "clean"; changed != (len(versions) > 1) {
					t.Errorf("%q: versions %v", path, versions)
				}
			}
		})
	}
}
