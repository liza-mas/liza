package install

import (
	"cmp"
	"path/filepath"
	"testing"

	"github.com/liza-mas/liza/internal/agentlaunch"
	"github.com/liza-mas/liza/internal/models"
)

func TestOracleInitWorkspace(t *testing.T) {
	skipUnlessLinux(t)
	cases := []string{"default", "all-config", "refuse-uncommitted-spec", "refuse-reinit"}
	for _, provider := range providers {
		cases = append(cases, "default-cli-"+provider)
	}
	for _, name := range cases {
		t.Run(name, func(t *testing.T) {
			f := newFixture(t)
			f.materialiseRepo(t, name != "refuse-uncommitted-spec")
			f.invoke(t, "prerequisite-setup", "", false, 0, "setup", "--yes")
			if name == "refuse-reinit" {
				f.invoke(t, "prerequisite-init", "", false, 0, "init", "Oracle goal", "--yes")
			}
			beforeState := readOptional(t, f.project, ".liza/state.yaml")
			beforeTree := f.manifest(t, f.project)
			beforeGit := f.gitSnapshot(t)
			args, stdin, expected := []string{"init", "Oracle goal", "--yes"}, "", 0
			switch name {
			case "all-config":
				args = append(args, "--branch", "integ", "--post-worktree-cmd", "true", "--entry-point", "general-objective",
					"--max-instances", "2", "--validation-execution", "local", "--auto-resume", "--no-follow-up",
					"--agent-env-deny", "FOO", "--copy-worktree-env-files")
			case "refuse-uncommitted-spec":
				expected = 1
			case "refuse-reinit":
				args, stdin, expected = []string{"init", "Oracle goal"}, "n\n", 1
			case "default":
			default:
				provider := name[len("default-cli-"):]
				args = append(args, "--default-cli", provider)
				// init refuses a default CLI whose executable is not on PATH.
				// Installed only now, so setup's provider detection is unchanged.
				executable := cmp.Or(agentlaunch.AgentToolRegistry(models.Config{})[provider].Executable, provider)
				writeFile(t, filepath.Join(f.bin, executable), []byte("#!/bin/sh\nexit 0\n"), 0o755)
			}
			f.invoke(t, "init", stdin, false, expected, args...)
			prefix := "init/" + name
			f.checkHuman(t, prefix)
			f.checkState(t, prefix, beforeState, readOptional(t, f.project, ".liza/state.yaml"))
			f.checkManifest(t, prefix+".project", f.project, beforeTree)
			f.normaliser().CheckState(t, prefix+".git-effects", beforeGit, f.gitSnapshot(t))
			f.checkActivations(t, prefix)
		})
	}
}
