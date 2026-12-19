package main

import (
	"fmt"
	"os"
	"regexp"
	"strings"
	"time"

	"github.com/liza-mas/liza/internal/ops"
	"github.com/spf13/cobra"
	"github.com/spf13/pflag"
)

// Flag parsing of resume --expect-checkpoint (and the --changed-by guard that
// keeps an empty actor from swallowing it).

// swallowGuardValue refuses, as the flag is parsed, any assignment whose value
// is another registered flag of cmd (`--changed-by $actor
// --expect-checkpoint=none` with $actor unset), which would otherwise drop that
// flag and its check silently. The end-of-flags marker `--` is refused the
// same way: taken as a value, it stops the update-channel pre-parse and leaves
// what follows to flags that do not check their values. Checking every
// assignment, not the final value, also covers a later repeat of the flag
// overwriting the swallowed one.
type swallowGuardValue struct {
	pflag.Value
	cmd *cobra.Command
}

func (v swallowGuardValue) Set(value string) error {
	matched := registeredFlagToken(v.cmd, value)
	if value == "--" {
		matched = "the end-of-flags marker --"
	}
	if matched == "" {
		matched = attachedShorthandToken(v.cmd, value)
	}
	if matched != "" {
		return swallowedFlagError(value, matched)
	}
	return v.Value.Set(value)
}

func swallowedFlagError(value, matched string) error {
	return fmt.Errorf("value %q matches registered flag %s and may have been consumed after an empty shell expansion; use a non-flag actor (for example, human)", value, matched)
}

// attachedShorthandToken reports a registered shorthand flag of cmd given
// with an attached value (-C../other), which registeredFlagToken leaves to
// values such as Markdown reasons.
func attachedShorthandToken(cmd *cobra.Command, value string) string {
	if len(value) < 3 || value[0] != '-' || value[1] == '-' {
		return ""
	}
	shorthand := value[1:2]
	if cmd.Flags().ShorthandLookup(shorthand) != nil || cmd.InheritedFlags().ShorthandLookup(shorthand) != nil {
		return "-" + shorthand
	}
	return ""
}

func guardSwallowedFlag(cmd *cobra.Command, name string) {
	flag := cmd.Flags().Lookup(name)
	flag.Value = swallowGuardValue{Value: flag.Value, cmd: cmd}
}

// invocationArgs is the command line Cobra parses: os.Args[1:], as rootCmd
// runs without SetArgs. Tests that pass arguments through SetArgs replace it.
var invocationArgs = func() []string { return os.Args[1:] }

// expectCheckpointFlag is resume's checked-resume flag as written on a
// command line.
const expectCheckpointFlag = "--expect-checkpoint"

// requireExpectationParsedAsGiven refuses an ambiguous checked resume command
// line before any state is read. It scans the command line once, as Cobra
// hands it to resume's flag parser (commandFlagArgs), so every
// way an empty shell expansion can make one flag consume the next is refused
// at one point, whatever flag consumed what. A command line that names
// --expect-checkpoint (in any position, as a flag or as a value) must:
//   - name it exactly once, as the flag the parser read (not swallowed by
//     another flag, left as an argument, or repeated);
//   - contain no bare `--` (taken as a value it also stops the update-channel
//     pre-parse);
//   - select the project at most once (-C, -C<dir>, -C=<dir>, --project-root,
//     --project-root=<dir>);
//   - give no flag a value that is empty (-C "" selects the current
//     directory) or starts with `-`.
//
// A plain resume, which names no expectation, passes unchanged.
func requireExpectationParsedAsGiven(cmd *cobra.Command, argv []string) error {
	argv = commandFlagArgs(cmd, argv)
	occurrences := 0
	for _, arg := range argv {
		if arg == expectCheckpointFlag || strings.HasPrefix(arg, expectCheckpointFlag+"=") {
			occurrences++
		}
	}
	parsed := cmd.Flags().Changed("expect-checkpoint")
	if occurrences == 0 && !parsed {
		return nil
	}
	var problem string
	switch {
	case occurrences > 1:
		problem = fmt.Sprintf("%s is given %d times", expectCheckpointFlag, occurrences)
	case occurrences == 1 && !parsed:
		problem = expectCheckpointFlag + " was taken as another flag's value or as an argument, not as the expectation"
	case occurrences == 0 && parsed:
		problem = expectCheckpointFlag + " was parsed but is not on the command line"
	default:
		if problem = checkedResumeArgvProblem(cmd, argv); problem == "" {
			return nil
		}
	}
	return fmt.Errorf("%s; with %s the command line must be unambiguous (an empty unquoted variable makes a flag consume the next argument): quote variables (for example, \"$stamp\"), or attach values with =", problem, expectCheckpointFlag)
}

// commandFlagArgs is argv as Cobra hands it to cmd's flag parser: the names of
// the command path removed as ExecuteC removes them (Find, or Traverse), so a
// flag before the command name (`-vC resume ""`) takes the value pflag gives it.
func commandFlagArgs(cmd *cobra.Command, argv []string) []string {
	root := cmd.Root()
	find := root.Find
	if root.TraverseChildren {
		find = root.Traverse
	}
	if found, args, err := find(argv); err == nil && found == cmd {
		return args
	}
	return argv
}

// checkedResumeArgvProblem reports the first bare `--`, repeated project
// selector, or flag value that is empty or starts with `-` on argv, reading flags as cmd's
// parser does (a value either attached or in the next argument, single-dash
// shorthands grouped). It returns "" when there is none.
func checkedResumeArgvProblem(cmd *cobra.Command, argv []string) string {
	selectors := 0
	for i := 0; i < len(argv); i++ {
		arg := argv[i]
		if arg == "--" {
			return "the command line contains a bare --"
		}
		var flags []*pflag.Flag
		var attached []string // attached value per flag; "" when none
		switch {
		case strings.HasPrefix(arg, "--"):
			name, value, hasValue := strings.Cut(arg[2:], "=")
			flag := cmd.Flags().Lookup(name)
			if flag == nil {
				continue
			}
			flags = append(flags, flag)
			if hasValue {
				attached = append(attached, "="+value)
			} else {
				attached = append(attached, "")
			}
		case len(arg) > 1 && arg[0] == '-':
			for j := 1; j < len(arg); j++ {
				flag := cmd.Flags().ShorthandLookup(arg[j : j+1])
				if flag == nil {
					break
				}
				flags = append(flags, flag)
				if flag.NoOptDefVal == "" { // takes a value: the rest of the argument, if any
					attached = append(attached, arg[j+1:])
					break
				}
				attached = append(attached, "")
			}
		default:
			continue
		}
		for k, flag := range flags {
			if flag.Name == "project-root" {
				if selectors++; selectors > 1 {
					return "the project is selected more than once"
				}
			}
			if flag.NoOptDefVal != "" && attached[k] == "" {
				continue // a boolean without a value
			}
			value := strings.TrimPrefix(attached[k], "=")
			if attached[k] == "" {
				if i+1 >= len(argv) {
					continue
				}
				i++
				value = argv[i]
			}
			if value == "--" {
				return "the command line contains a bare -- (taken as the value of --" + flag.Name + ")"
			}
			// pflag keeps an empty value: -C "" selects the current directory. The
			// expectation's own value is left to its parser (a usage error).
			if value == "" && flag.Name != "expect-checkpoint" {
				return "flag --" + flag.Name + " has an empty value"
			}
			if strings.HasPrefix(value, "-") {
				return fmt.Sprintf("flag --%s has the value %q, which starts with -", flag.Name, value)
			}
		}
	}
	return ""
}

// expectedCheckpointStamp is the RFC 3339 shape --expect-checkpoint accepts:
// time.Parse alone would also take a comma fraction, more than nine digits
// (truncated) and offsets such as +00:60, each read as another instant.
var expectedCheckpointStamp = regexp.MustCompile(`^\d{4}-\d{2}-\d{2}T\d{2}:\d{2}:\d{2}(\.\d{1,9})?(Z|[+-]([01]\d|2[0-3]):[0-5]\d)$`)

// parseExpectedCheckpoint reads --expect-checkpoint: none, or an RFC 3339
// instant with at most nanosecond precision.
func parseExpectedCheckpoint(raw string) (ops.CheckpointExpectation, error) {
	if raw == "none" {
		return ops.ExpectNoCheckpoint(), nil
	}
	invalid := fmt.Errorf("invalid --expect-checkpoint %q: want none or an RFC 3339 timestamp with at most nine fractional digits after a dot, such as 2026-12-17T09:30:00.123456789Z", raw)
	if !expectedCheckpointStamp.MatchString(raw) {
		return ops.CheckpointExpectation{}, invalid
	}
	parsed, err := time.Parse(time.RFC3339Nano, raw)
	if err != nil {
		return ops.CheckpointExpectation{}, invalid
	}
	return ops.ExpectCheckpointAt(parsed), nil
}
