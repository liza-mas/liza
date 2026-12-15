package embedded

import (
	"bufio"
	"os"
	"strings"
	"testing"
)

// A pipeline.yaml that already is the embedded version is left alone: no question,
// and no backup that would replace an earlier pipeline.yaml.bak holding edits.
func TestWritePipelineConfigLeavesTheEmbeddedVersionAlone(t *testing.T) {
	dir := t.TempDir()
	path := PipelineConfigPath(dir)
	if err := os.WriteFile(path, PipelineConfigContent(), 0o644); err != nil {
		t.Fatal(err)
	}
	backup := path + ".bak"
	if err := os.WriteFile(backup, []byte("my edited pipeline\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	// An empty reader: a question would fail on end of input.
	if err := WritePipelineConfigWithOptions(dir, bufio.NewReader(strings.NewReader("")), ConfirmOptions{}); err != nil {
		t.Fatalf("asked about an identical pipeline.yaml: %v", err)
	}
	if kept, _ := os.ReadFile(backup); string(kept) != "my edited pipeline\n" {
		t.Fatalf("pipeline.yaml.bak = %q, want the earlier edits kept", kept)
	}
}
