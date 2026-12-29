package ops

import (
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"github.com/liza-mas/liza/internal/brand"
	"github.com/liza-mas/liza/internal/secretmask"
	"github.com/liza-mas/liza/internal/shellwrite"
	"github.com/liza-mas/liza/internal/toolresult"
)

// checkCommand is a call that could be a check, read far enough to compare it
// with a declared one. No test runner is named here: what a check is comes from
// the project's own validation commands.
type checkCommand struct {
	call    shellwrite.Call
	program string
	// words are the operations the call may name. An option whose arity is
	// unknown leaves two: its value and the operand after it.
	words []string
	// open marks a call that names no operation, only options or paths: a bare
	// runner, or one given the files to run.
	open bool
	// script is the path that stands for the operation, when no option before
	// it could have taken it as a value.
	script string
	// maybeScript holds the paths before it that are either an option's value or
	// the script: python -I a.py runs a.py, pytest --junitxml a.xml does not.
	maybeScript []string
	// moves are the values of the options that change the working directory.
	moves []string
	// others are the values of every other option, and all words after a --.
	others []string
}

// neverChecks are programs that inspect or arrange files. They run none of a
// project's checks, so their calls are left alone without reading state.
var neverChecks = map[string]bool{
	"[": true, "awk": true, "basename": true, "cat": true, "cmp": true, "comm": true, "command": true, "cp": true, "curl": true, "cut": true, "date": true,
	"df": true, "diff": true, "dirname": true, "du": true, "echo": true, "egrep": true, "exit": true, "false": true, "fgrep": true, "file": true,
	"find": true, "free": true, "gh": true, "git": true, "grep": true, "head": true, "jq": true, "kill": true, "less": true, "ln": true, "ls": true,
	"mkdir": true, "mktemp": true, "mv": true, "nl": true, "nproc": true, "printenv": true, "printf": true, "ps": true, "pwd": true, "read": true,
	"readlink": true, "realpath": true,
	"rg": true, "rm": true, "rmdir": true, "sed": true, "set": true, "sha256sum": true, "sleep": true, "sort": true, "stat": true, "tail": true,
	"tee": true, "test": true, "touch": true, "tr": true, "tree": true, "true": true, "type": true, "uniq": true, "uptime": true, "wait": true, "wc": true,
	"which": true, "yq": true,
}

// moveOption is an option that makes its program work in another directory.
type moveOption struct {
	name     string
	attached bool // the value may follow without a separator
}

// moveOptions lists, per program, the options known to change the directory it
// works in when they stand before the operation. It is closed on purpose: an
// option missing from it is never taken for a change of directory, only for a
// reason to doubt one (ADR-0271).
var moveOptions = map[string][]moveOption{
	"bun":  {{name: "--cwd"}},
	"go":   {{name: "-C"}},
	"make": {{name: "-C", attached: true}, {name: "--directory"}},
	"npm":  {{name: "--prefix"}},
}

// moveAfterOperation holds the operations that a move option may also follow.
var moveAfterOperation = map[string]string{"bun": "run"}

// candidateChecks returns the calls of a command that could be checks.
func candidateChecks(attempt DirectCheckAttempt) []checkCommand {
	engine := brand.RuntimeValues().BinaryName
	var candidates []checkCommand
	for _, call := range shellwrite.Calls(attempt.Command, attempt.Dir, attempt.Getenv, carriedByEngine) {
		name := filepath.Base(call.Args[0])
		if neverChecks[name] || name == engine || strings.Contains(name, shellwrite.Unresolved) {
			continue
		}
		if candidate, ok := readCheckCommand(call); ok {
			candidates = append(candidates, candidate)
		}
	}
	return candidates
}

// engineValueOptions are the options of the engine and of its two carriers
// whose value is the next word. None of them moves the carried command.
var engineValueOptions = []string{"-C", "--project-root", "--update-channel", "--max-wait", "--task", "--timeout"}

// carriedByEngine returns the command that the engine's own admit or run-live
// runs, in the directory it is itself run in.
func carriedByEngine(args []string) []string {
	if len(args) == 0 || filepath.Base(args[0]) != brand.RuntimeValues().BinaryName {
		return nil
	}
	carrier := false
	for i := 1; i < len(args); i++ {
		switch arg := args[i]; {
		case arg == "--":
			if !carrier {
				return nil
			}
			return args[i+1:]
		case slices.Contains(engineValueOptions, arg):
			i++
		case strings.HasPrefix(arg, "-"):
		case carrier:
			return args[i:]
		case arg != "admit" && arg != "run-live":
			return nil
		default:
			carrier = true
		}
	}
	return nil
}

// inlineCodeOptions take a program's text as their value.
var inlineCodeOptions = []string{"-c", "-e", "-p", "--eval", "--print"}

// readCheckCommand reads a call's operation and directory options. It reports
// false for one that asks for help, or runs a text rather than something the
// project holds.
func readCheckCommand(call shellwrite.Call) (checkCommand, bool) {
	args := call.Args[1:]
	c := checkCommand{call: call, program: programName(call.Args[0])}
	if ownArgs(args, "--help", "--version") {
		return c, false
	}
	// python -m <module> runs the module, which may also be a program.
	if at := slices.Index(args, "-m"); c.program == "python" && at >= 0 && at+1 < len(args) && !slices.ContainsFunc(args[:at], isOperand) {
		c.program, args = args[at+1], args[at+2:]
	}
	i, definite := 0, false
	for ; i < len(args) && !definite; i++ {
		arg := args[i]
		if value, width, ok := c.moveAt(args[i:]); ok {
			c.moves = append(c.moves, value)
			i += width - 1
			continue
		}
		if arg == "-" {
			return c, false // The program is read from standard input.
		}
		if definite = isOperand(arg); definite {
			if c.operation(arg) {
				c.script = arg
			}
			continue
		}
		if arg == "--" || strings.Contains(arg, "=") || i+1 == len(args) || !isOperand(args[i+1]) {
			c.others = append(c.others, optionValue(arg)...)
			continue
		}
		value := args[i+1]
		if slices.Contains(inlineCodeOptions, arg) && strings.ContainsAny(value, " \t\n();") {
			return c, false
		}
		if c.operation(value) {
			c.maybeScript = append(c.maybeScript, value)
		}
		c.others = append(c.others, value)
		i++
	}
	if !definite {
		if call.Stdin && len(c.words) == 0 && !c.open {
			return c, false // An interpreter fed its program.
		}
		c.open = true
	}
	if after := moveAfterOperation[c.program]; after != "" && slices.Contains(c.words, after) {
		for i < len(args) {
			value, width, ok := c.moveAt(args[i:])
			if !ok {
				break
			}
			c.moves = append(c.moves, value)
			i += width
		}
	}
	c.others = append(c.others, otherValues(args[i:])...)
	return c, true
}

func isOperand(arg string) bool { return !strings.HasPrefix(arg, "-") }

// ownArgs reports one of options among the arguments before a --.
func ownArgs(args []string, options ...string) bool {
	if at := slices.Index(args, "--"); at >= 0 {
		args = args[:at]
	}
	return slices.ContainsFunc(args, func(arg string) bool { return slices.Contains(options, arg) })
}

// programName is a program's name without its directory or version suffix.
func programName(program string) string {
	base := filepath.Base(program)
	if name := strings.TrimRight(base, "0123456789."); name != "" {
		return name
	}
	return base
}

// operation reads an operand as the operation and reports whether it is a path.
func (c *checkCommand) operation(operand string) bool {
	if strings.ContainsAny(operand, "/.") {
		c.open = true
		return true
	}
	c.words = append(c.words, operand)
	return false
}

// moveAt reads a change-directory option at the start of args and returns its
// value and the number of words it takes.
func (c *checkCommand) moveAt(args []string) (value string, width int, ok bool) {
	for _, option := range moveOptions[c.program] {
		if args[0] == option.name && len(args) > 1 {
			return args[1], 2, true
		}
		if value, ok := strings.CutPrefix(args[0], option.name+"="); ok {
			return value, 1, true
		}
		if value, ok := strings.CutPrefix(args[0], option.name); ok && option.attached && value != "" {
			return value, 1, true
		}
	}
	return "", 0, false
}

// otherValues returns what the options in args may take as values, and every
// word after a --, where the program's own options end.
func otherValues(args []string) []string {
	var values []string
	for i, arg := range args {
		switch {
		case arg == "--":
			for _, word := range args[i+1:] {
				values = append(values, append(optionValue(word), word)...)
			}
			return values
		case isOperand(arg):
			if i > 0 && !isOperand(args[i-1]) {
				values = append(values, arg)
			}
		default:
			values = append(values, optionValue(arg)...)
		}
	}
	return values
}

// optionValue returns the value an option carries in its own word.
func optionValue(arg string) []string {
	if _, value, ok := strings.Cut(arg, "="); ok {
		return []string{value}
	}
	if len(arg) > 2 && arg[0] == '-' && arg[1] != '-' {
		return []string{arg[2:]}
	}
	return nil
}

// namesPath reports a word that is an existing file or directory where the check
// works, or in the project when that cannot be told: pytest tests names a path
// as pytest ./tests does.
func (c checkCommand) namesPath(root string) bool {
	dir, known := c.workDir()
	if !known {
		dir = root
	}
	return slices.ContainsFunc(c.words, func(word string) bool {
		if strings.Contains(word, shellwrite.Unresolved) {
			return false
		}
		_, err := os.Stat(filepath.Join(dir, word))
		return err == nil
	})
}

// sameCheck reports two calls of one program that name the same operation, or
// both none.
func (c checkCommand) sameCheck(other checkCommand) bool {
	if c.program != other.program {
		return false
	}
	return c.open && other.open || slices.ContainsFunc(c.words, func(word string) bool { return slices.Contains(other.words, word) })
}

// outside reports a check whose script the project does not hold, such as a
// probe in a temporary directory.
func (c checkCommand) outside(root string) bool {
	scripts := []string{c.script}
	if program := c.call.Args[0]; strings.Contains(program, "/") && strings.Contains(c.program, ".") {
		scripts = append(scripts, program)
	}
	return c.anyOutside(root, scripts)
}

// maybeOutside reports a check that may run a script the project does not hold.
func (c checkCommand) maybeOutside(root string) bool { return c.anyOutside(root, c.maybeScript) }

func (c checkCommand) anyOutside(root string, scripts []string) bool {
	dir, known := c.workDir()
	return slices.ContainsFunc(scripts, func(script string) bool {
		path, ok := joinKnown(dir, known, script)
		return ok && !placeOf(root, path).inside
	})
}

// workDir is the directory the check works in: the shell's, moved by the
// options known to change it. It is not known when either cannot be told.
func (c checkCommand) workDir() (dir string, known bool) {
	dir, known = c.call.Dir, c.call.DirKnown
	for _, move := range c.moves {
		dir, known = joinKnown(dir, known, move)
	}
	return dir, known
}

// pointsElsewhere reports an option that names another checkout than dir's. The
// check may then work there, so dir is no longer certain.
func (c checkCommand) pointsElsewhere(root, dir string) bool {
	here := placeOf(root, dir)
	return slices.ContainsFunc(c.others, func(value string) bool {
		if strings.Contains(value, shellwrite.Unresolved) {
			return true
		}
		path, ok := joinKnown(dir, true, value)
		if !ok {
			return false
		}
		there := placeOf(root, path)
		return there.inside && !there.sameCheckout(here)
	})
}

func joinKnown(dir string, known bool, path string) (string, bool) {
	if path == "" || strings.Contains(path, shellwrite.Unresolved) {
		return "", false
	}
	if absolute, ok := shellwrite.AbsolutePath(path); ok {
		return absolute, true
	}
	return filepath.Join(dir, path), known
}

func isDirectory(path string) bool {
	info, err := os.Stat(path)
	return err == nil && info.IsDir()
}

// directCheckTextLimit bounds a check's text in messages and records.
const directCheckTextLimit = 300

var (
	// credentialName matches the name of an option, variable or header that
	// carries a credential, and the schemes that introduce one.
	credentialName = regexp.MustCompile(`(?i)(?:api|access|private)[_-]?key|secret|token|passw(?:or)?d|passphrase|pwd|credential|auth|cookie|^(?:bearer|basic)$`)
	// namedValue is a name and what separates it from its value inside a word.
	namedValue   = regexp.MustCompile(`([A-Za-z0-9_.-]+)["']?(?:\s*(?:=>|[:=])\s*|\s+)`)
	userPassword = regexp.MustCompile(`^(["']?(?:--user=["']?)?[^:=]*:).`)
	urlPassword  = regexp.MustCompile(`(://[^/\s:@]*:)\S+@`)
)

// maskedWord hides the credential a word of a command holds. before is the word
// it follows. It hides whatever stands where a credential would: the digest
// kept beside the text still tells two commands apart.
func maskedWord(before, word string) string {
	option := strings.Trim(before, `"'`)
	if strings.HasPrefix(option, "-") && !strings.Contains(option, "=") && (credentialName.MatchString(option) || secretmask.IsSecretKey(option)) {
		return acceptanceMaskedValue
	}
	word = toolresult.Redact(urlPassword.ReplaceAllString(word, "${1}"+acceptanceMaskedValue+"@"))
	if option == "-u" || option == "--user" || strings.HasPrefix(strings.Trim(word, `"'`), "--user=") {
		if at := userPassword.FindStringSubmatchIndex(word); at != nil {
			return word[:at[3]] + acceptanceMaskedValue
		}
	}
	for _, at := range namedValue.FindAllStringSubmatchIndex(word, -1) {
		if name := word[at[2]:at[3]]; at[1] < len(word) && (credentialName.MatchString(name) || secretmask.IsSecretKey(name)) {
			return word[:at[1]] + acceptanceMaskedValue
		}
	}
	return word
}

// masked returns a check's text as messages and records show it. It hides the
// session's secrets and the credentials the command itself carries, which
// masking by environment value cannot know.
func (attempt DirectCheckAttempt) masked(call shellwrite.Call) string {
	words, before := make([]string, len(call.Words)), ""
	for i, word := range call.Words {
		words[i], before = maskedWord(before, word), word
	}
	text := strings.Join(words, " ")
	if generation := attempt.Authority.Generation; generation != "" {
		text = strings.ReplaceAll(text, generation, acceptanceMaskedValue)
	}
	text = acceptanceExecutionMask(os.Environ())(text)
	return boundedString(strings.Join(strings.Fields(text), " "), directCheckTextLimit)
}
