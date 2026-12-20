package worktreeexclude

import (
	"os"
	"testing"

	"github.com/liza-mas/liza/internal/testhelpers"
)

// A developer's global core.excludesFile would make EnsurePrivateExclude
// refuse to install the private exclude.
func TestMain(m *testing.M) {
	os.Exit(testhelpers.RunWithEmptyGlobalGitConfig(m))
}
