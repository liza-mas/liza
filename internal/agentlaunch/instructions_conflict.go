package agentlaunch

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"github.com/pelletier/go-toml/v2"

	"github.com/liza-mas/liza/internal/models"
	"github.com/liza-mas/liza/internal/paths"
	"github.com/liza-mas/liza/internal/providers"
)

// codexInstructionsKey is the Codex config key that carries the contracts. It
// holds one value: the last -c wins, and any -c replaces the config files'.
const codexInstructionsKey = "developer_instructions"

// codexInstructionsArgRE matches an argument that sets codexInstructionsKey:
// the value of -c/--config, alone or joined to its flag.
var codexInstructionsArgRE = regexp.MustCompile(`^(?:-c=?|--config=)?\s*` + codexInstructionsKey + `\s*=`)

func setsCodexInstructions(args []string) bool {
	return slices.ContainsFunc(args, codexInstructionsArgRE.MatchString)
}

// claudePromptFileArgRE matches the Claude flags that keep one file, the last.
// --append-system-prompt text is kept next to the file, so it does not collide.
var claudePromptFileArgRE = regexp.MustCompile(`^--append-(?:subagent-)?system-prompt-file(?:=|$)`)

// claudePromptFileConflict returns why injecting the contracts would replace a
// prompt file the tool's arguments already give Claude, or "" when it would not.
func claudePromptFileConflict(req LaunchPlanRequest, toolName string, tool models.AgentToolConfig) string {
	for _, args := range toolArgLists(req, toolName, tool) {
		if i := slices.IndexFunc(args, claudePromptFileArgRE.MatchString); i >= 0 {
			flag, _, _ := strings.Cut(args[i], "=")
			return fmt.Sprintf("the claude arguments in agent_tools set %s, which the contracts would replace", flag)
		}
	}
	return ""
}

// toolArgLists returns every argument list a launch of tool can use, expanded by
// the launcher's own functions, so a collision is judged on what the CLI gets.
// An argument that does not render is kept as written: a launch using it fails.
//
// The bootstrap prompt asks before the launch has its prompt, prompt file and
// outputs directory. Generated text and paths cannot form a colliding setting, so
// the answer does not depend on them.
func toolArgLists(req LaunchPlanRequest, toolName string, tool models.AgentToolConfig) [][]string {
	vars := launchTemplateVars(req, toolName)
	// Adds the session variables; an error here fails the launch itself.
	_, _, _ = expandLaunchSession(req, toolName, tool, providers.BackendCLI, vars)
	lists := [][]string{
		renderArgsLeniently(tool.RunArgs, vars),
		renderArgsLeniently(tool.LoggedRunArgs, vars),
		renderArgsLeniently(tool.InteractiveArgs, vars),
	}
	if model := strings.TrimSpace(req.Model); model != "" {
		lists = append(lists, renderArgsLeniently(tool.ModelArgs, map[string]string{templateVarModel: model}))
	}
	return lists
}

func renderArgsLeniently(args []string, vars map[string]string) []string {
	out := slices.Clone(args)
	for i, arg := range args {
		if rendered, err := renderArg(arg, vars); err == nil {
			out[i] = rendered
		}
	}
	return out
}

// codexInstructionsConflict returns why injecting the contracts would collide
// with instructions the user already gives Codex, or "" when it would not. Set
// in the tool's arguments they would replace the contracts, while the launch
// still let the session past the read gate; set in a config file they would be
// replaced by the contracts. Every argument list counts, whichever the launch
// uses, so the bootstrap prompt and the launch reach the same answer.
//
// Not read: a file selected with --profile, and a CODEX_HOME set only in an
// agent env file. The contracts replace instructions set there.
func codexInstructionsConflict(req LaunchPlanRequest, toolName string, tool models.AgentToolConfig) string {
	for _, args := range toolArgLists(req, toolName, tool) {
		if setsCodexInstructions(args) {
			return fmt.Sprintf("the codex arguments in agent_tools set %s, which would replace the contracts", codexInstructionsKey)
		}
	}
	files := []string{filepath.Join(req.ProjectRoot, ".codex", "config.toml")}
	codexHome := os.Getenv("CODEX_HOME")
	if codexHome == "" {
		if home, err := paths.UserHomeDir(); err == nil {
			codexHome = filepath.Join(home, ".codex")
		}
	}
	if codexHome != "" {
		files = append(files, filepath.Join(codexHome, "config.toml"))
	}
	for _, file := range files {
		data, err := os.ReadFile(file)
		if os.IsNotExist(err) {
			continue
		}
		if err != nil {
			return fmt.Sprintf("cannot check %s for %s: %v", file, codexInstructionsKey, err)
		}
		var config struct {
			DeveloperInstructions string `toml:"developer_instructions"`
		}
		if err := toml.Unmarshal(data, &config); err != nil {
			// Not err: a parse error can quote the file, which may hold secrets.
			return fmt.Sprintf("cannot check %s for %s: it does not parse", file, codexInstructionsKey)
		}
		if config.DeveloperInstructions != "" {
			return fmt.Sprintf("%s sets %s, which the contracts would replace", file, codexInstructionsKey)
		}
	}
	return ""
}
