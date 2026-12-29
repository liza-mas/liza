package commands

import (
	"fmt"

	"github.com/liza-mas/liza/internal/ops"
)

// PrintDirectChecks lists the checks a session attempted that do not describe
// the commit its command is about. It prints nothing when there are none.
func PrintDirectChecks(report *ops.DirectCheckReport) {
	for i, line := range report.Lines() {
		if i > 0 {
			line = "  - " + line
		}
		fmt.Println(line)
	}
}
