//go:build windows

package atomicfile

import (
	"os"
	"path/filepath"
	"testing"
)

// A reader that holds the destination open blocks the first rename. The write
// must outlast it: a caller that loses the write loses what it recorded.
func TestWriteAndCopyOutlastAReaderOfTheDestination(t *testing.T) {
	for name, publish := range map[string]func(t *testing.T, dst string) error{
		"Write": func(_ *testing.T, dst string) error { return Write(dst, []byte("new")) },
		"Copy": func(t *testing.T, dst string) error {
			src := filepath.Join(t.TempDir(), "src")
			if err := os.WriteFile(src, []byte("new"), 0o644); err != nil {
				t.Fatal(err)
			}
			return Copy(src, dst)
		},
	} {
		t.Run(name, func(t *testing.T) {
			// GIVEN a destination a reader holds open until it has blocked one rename
			dst := filepath.Join(t.TempDir(), "signal")
			if err := os.WriteFile(dst, []byte("old"), 0o644); err != nil {
				t.Fatal(err)
			}
			reader, err := os.Open(dst)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = reader.Close() })
			attempts := 0
			previous := renameFile
			t.Cleanup(func() { renameFile = previous })
			renameFile = func(from, to string) error {
				attempts++
				err := os.Rename(from, to)
				if attempts == 1 {
					if err == nil {
						t.Error("fixture: the open reader did not block the rename")
					}
					_ = reader.Close()
				}
				return err
			}

			// WHEN the file is published
			err = publish(t, dst)

			// THEN the retry publishes it
			if err != nil {
				t.Fatalf("publish = %v, want nil", err)
			}
			if got, _ := os.ReadFile(dst); string(got) != "new" || attempts != 2 {
				t.Fatalf("content = %q after %d attempts, want %q after 2", got, attempts, "new")
			}
		})
	}
}
