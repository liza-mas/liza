package main

import (
	"testing"

	"github.com/liza-mas/liza/internal/procscan"
	"github.com/spf13/pflag"
)

// procscan reads an agent's command line to tell a live agent from a reused PID
// (DEV-1338). It must know every flag the agent command line can carry, and
// whether it takes a value, or it misreads the role.
func TestAgentArgvFlagsMatchTheCLI(t *testing.T) {
	check := func(flag *pflag.Flag) {
		takesValue, known := procscan.AgentArgvFlag(flag.Name)
		if !known || takesValue != (flag.NoOptDefVal == "") {
			t.Errorf("--%s: procscan knows it %v, takes a value %v; want known, takes a value %v",
				flag.Name, known, takesValue, flag.NoOptDefVal == "")
		}
		if flag.Shorthand != "" && procscan.AgentArgvShorthand(flag.Shorthand[0]) != flag.Name {
			t.Errorf("-%s: procscan does not read it as --%s", flag.Shorthand, flag.Name)
		}
	}
	agentCmd.InitDefaultHelpFlag()
	agentCmd.Flags().VisitAll(check)
	rootCmd.PersistentFlags().VisitAll(check)
}
