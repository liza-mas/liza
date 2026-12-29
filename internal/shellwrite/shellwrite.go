// Package shellwrite recognizes what a shell command line does explicitly: the
// files it writes (Recognize) through redirections, the common file utilities
// and the git subcommands that change a worktree, and the programs it runs with
// the directory each one starts in (Calls). It never runs anything, and it
// reports nothing for what it cannot resolve: a program that writes files of its
// own accord is invisible to it (ADR-0268).
package shellwrite

import (
	"errors"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"mvdan.cc/sh/v3/expand"
	"mvdan.cc/sh/v3/syntax"
)

// Write is one recognized write.
type Write struct {
	// Path is absolute, as AbsolutePath defines it, and lexically clean.
	Path string
	// Tree marks a git operation that may change any file of the worktree
	// holding Path.
	Tree bool
	// Dir marks creating a directory, or removing an empty one. Any other write
	// of a directory reaches the files below it.
	Dir bool
	// Follows marks an operation that writes through a symlink at Path rather
	// than replacing it.
	Follows bool
	// Restores marks a git command that puts back Path from RestoreSource, a
	// treeish, or from the index when that is empty.
	Restores      bool
	RestoreSource string
	// Checkout is set, with Tree, on a git checkout whose first operand is a
	// revision or a file missing from the worktree: only git can tell.
	Checkout *Checkout
	// Removes marks a git rm of Path.
	Removes bool
}

// Checkout is what a git checkout run in the write's Path does, by what git
// takes its first operand for.
type Checkout struct {
	Operand string
	// AsRevision is empty when the command then switches branches.
	AsRevision, AsFiles []Write
}

// Unresolved stands for a word only running the command would tell. It keeps
// the other operands in their place and never becomes a path.
const Unresolved = "\x00"

var errProcSubst = errors.New("process substitution is not run")

// maxNesting bounds how deep `sh -c` strings are followed.
const maxNesting = 4

// Recognize returns the writes command makes when run in dir. getenv resolves
// the variables the command does not assign itself. A command that does not
// parse yields nothing, and so does one the parser fails on: a crash of the
// calling hook would block the tool call.
func Recognize(command, dir string, getenv func(string) string) []Write {
	return scan(&scanner{getenv: getenv}, command, dir).writes
}

func scan(s *scanner, command, dir string) (scanned *scanner) {
	defer func() {
		if recover() != nil {
			scanned = &scanner{}
		}
	}()
	s.script(command, &env{dir: dir, known: dir != "", vars: map[string]string{}}, 0)
	return s
}

type scanner struct {
	getenv func(string) string
	writes []Write

	// What Calls reports; see calls.go.
	calls   []Call
	carried func(args []string) []string
	source  string // the script being read, which positions refer to
	acted   bool   // something other than an assignment or a cd came before
	guarded int    // above 0 where the command may not run, or run repeatedly
	stdin   bool   // the current command is given its standard input
	unsure  bool   // a file whose path cannot be told was written
}

// env is the shell state that decides where a relative path points.
type env struct {
	dir   string
	known bool              // dir is certain, provided every cd ran and succeeded
	vars  map[string]string // assigned literally by the command itself
	unset map[string]bool   // assigned to something unresolvable
	doubt bool              // a cd may not have run, or may have failed
	// chained is set after a cd that ran only if the command before it
	// succeeded: certain for the rest of that && chain, in doubt after it.
	chained bool
}

func (e *env) sub() *env {
	return &env{dir: e.dir, known: e.known, vars: maps.Clone(e.vars), unset: maps.Clone(e.unset), doubt: e.doubt, chained: e.chained}
}

func (s *scanner) script(source string, e *env, depth int) {
	if depth > maxNesting {
		return
	}
	file, err := syntax.NewParser(syntax.Variant(syntax.LangBash)).Parse(strings.NewReader(source), "")
	if err != nil {
		return
	}
	outer := s.source
	s.source = source
	s.stmts(file.Stmts, e, depth)
	s.source = outer
}

func (s *scanner) stmts(stmts []*syntax.Stmt, e *env, depth int) {
	for _, stmt := range stmts {
		s.stmt(stmt, e, depth)
		e.doubt, e.chained = e.doubt || e.chained, false
	}
}

func (s *scanner) stmt(stmt *syntax.Stmt, e *env, depth int) {
	if stmt == nil {
		return
	}
	for _, redirect := range stmt.Redirs {
		switch redirect.Op {
		case syntax.RdrOut, syntax.AppOut, syntax.RdrInOut, syntax.RdrClob, syntax.RdrAll, syntax.AppAll, syntax.RdrAllClob, syntax.AppAllClob, syntax.AppClob:
			for _, target := range s.fields(e, redirect.Word) {
				s.through(e, target)
			}
		}
		s.substitutions(redirect.Word, e, depth)
	}
	if stmt.Background {
		e = e.sub()
	}
	outer := s.stdin
	s.stdin = outer || slices.ContainsFunc(stmt.Redirs, givesInput)
	s.command(stmt.Cmd, e, depth)
	s.stdin = outer
}

func (s *scanner) command(command syntax.Command, e *env, depth int) {
	switch c := command.(type) {
	case *syntax.CallExpr:
		s.call(c, e, depth)
	case *syntax.DeclClause:
		s.assign(c.Args, e, depth)
	case *syntax.BinaryCmd:
		if c.Op == syntax.Pipe || c.Op == syntax.PipeAll {
			first := len(s.calls)
			s.stmt(c.X, e.sub(), depth)
			right, outer, written := len(s.calls), s.stdin, len(s.writes)
			s.stdin = true
			s.stmt(c.Y, e.sub(), depth)
			s.stdin = outer
			// Both sides run at once: what the right one writes, the left one
			// may see.
			for i := first; i < right; i++ {
				s.calls[i].Writes = slices.Concat(s.calls[i].Writes, s.writes[written:])
				s.calls[i].WritesUnknown = s.calls[i].WritesUnknown || s.unsure
			}
			return
		}
		s.andOr(c, e, depth)
	case *syntax.Block:
		s.stmts(c.Stmts, e, depth)
	case *syntax.Subshell:
		s.stmts(c.Stmts, e.sub(), depth)
	case *syntax.IfClause:
		for clause := c; clause != nil; clause = clause.Else {
			s.perhaps(clause.Cond, e, depth)
			s.perhaps(clause.Then, e, depth)
		}
	case *syntax.WhileClause:
		s.perhaps(c.Cond, e, depth)
		s.perhaps(c.Do, e, depth)
	case *syntax.ForClause:
		s.loop(c, e, depth)
	case *syntax.CaseClause:
		for _, item := range c.Items {
			s.perhaps(item.Stmts, e, depth)
		}
	case *syntax.TimeClause:
		s.stmt(c.Stmt, e, depth)
	case *syntax.FuncDecl:
		s.perhaps([]*syntax.Stmt{c.Body}, e.sub(), depth)
	default:
		s.acted = true // A test such as [[ ... ]] can decide what follows.
	}
}

// loop runs the body once per literal word, so `for f in a b` names both.
func (s *scanner) loop(c *syntax.ForClause, e *env, depth int) {
	words, ok := c.Loop.(*syntax.WordIter)
	if !ok {
		s.perhaps(c.Do, e, depth)
		return
	}
	values, resolved := s.resolve(e, words.Items...)
	if !resolved || len(values) == 0 {
		e.forget(words.Name.Value)
		s.perhaps(c.Do, e, depth)
		return
	}
	for _, value := range values {
		e.set(words.Name.Value, value)
		s.perhaps(c.Do, e, depth)
	}
}

func (e *env) set(name, value string) {
	e.vars[name] = value
	delete(e.unset, name)
}

func (e *env) forget(name string) {
	delete(e.vars, name)
	if e.unset == nil {
		e.unset = map[string]bool{}
	}
	e.unset[name] = true
}

func (s *scanner) assign(assigns []*syntax.Assign, e *env, depth int) {
	for _, a := range assigns {
		if a.Name == nil {
			continue
		}
		s.substitutions(a.Value, e, depth)
		value, err := expand.Literal(s.config(e), a.Value)
		if err != nil || a.Append || a.Array != nil || a.Index != nil {
			e.forget(a.Name.Value)
			continue
		}
		e.set(a.Name.Value, value)
	}
}

// substitutions scans the commands inside $(...) of a word.
func (s *scanner) substitutions(word *syntax.Word, e *env, depth int) {
	if word == nil {
		return
	}
	syntax.Walk(word, func(node syntax.Node) bool {
		switch n := node.(type) {
		case *syntax.CmdSubst:
			s.stmts(n.Stmts, e.sub(), depth)
			return false
		case *syntax.ProcSubst:
			s.stmts(n.Stmts, e.sub(), depth)
			return false
		}
		return true
	})
}

func (s *scanner) config(e *env) *expand.Config {
	return &expand.Config{NoUnset: true, ReadDir2: os.ReadDir, NullGlob: true, ProcSubst: func(*syntax.ProcSubst) (string, error) { return "", errProcSubst }, Env: expand.FuncEnviron(func(name string) string {
		if value, ok := e.vars[name]; ok {
			return value
		}
		if e.unset[name] {
			return ""
		}
		if name == "PWD" {
			if e.known {
				return e.dir
			}
			return ""
		}
		return s.getenv(name)
	})}
}

// resolve expands words; ok is false when any of them depends on something
// only running the command would tell.
func (s *scanner) resolve(e *env, words ...*syntax.Word) (fields []string, ok bool) {
	ok = true
	for _, word := range words {
		expanded, err := expand.Fields(s.config(e), word)
		if err != nil {
			ok = false
			fields = append(fields, Unresolved)
			continue
		}
		fields = append(fields, expanded...)
	}
	return fields, ok
}

// fields expands words, with Unresolved in place of those it cannot tell.
func (s *scanner) fields(e *env, words ...*syntax.Word) []string {
	fields, _ := s.resolve(e, words...)
	return fields
}

// absolute resolves a path operand; it reports false when it depends on an
// unknown working directory.
func (e *env) absolute(operand string) (string, bool) {
	if operand == "" || operand == "-" || strings.Contains(operand, Unresolved) {
		return "", false
	}
	if path, ok := AbsolutePath(operand); ok {
		return path, true
	}
	if !e.known {
		return "", false
	}
	return filepath.Join(e.dir, operand), true
}

// add records a write of kind at each operand.
func (s *scanner) add(e *env, kind Write, operands ...string) {
	for _, operand := range operands {
		if path, ok := e.absolute(operand); ok {
			kind.Path = path
			s.writes = append(s.writes, kind)
		}
	}
}

func (s *scanner) file(e *env, operands ...string) { s.add(e, Write{}, operands...) }

// through is file for an operation that opens its target, following links.
func (s *scanner) through(e *env, operands ...string) {
	s.unsure = s.unsure || slices.ContainsFunc(operands, func(operand string) bool {
		_, ok := e.absolute(operand)
		return !ok
	})
	s.add(e, Write{Follows: true}, operands...)
}

func (s *scanner) call(c *syntax.CallExpr, e *env, depth int) {
	for _, word := range c.Args {
		s.substitutions(word, e, depth)
	}
	if len(c.Args) == 0 {
		s.assign(c.Assigns, e, depth)
		return
	}
	// Assignments before a command reach only that command, whose operands
	// were expanded without them.
	words, dirs := unwrapped(s.fields(e, c.Args...))
	for s.carried != nil {
		inner := s.carried(words)
		if inner == nil {
			break
		}
		var more []string
		words, more = unwrapped(inner)
		dirs = append(dirs, more...)
	}
	if len(dirs) > 0 {
		e = e.sub()
		for _, dir := range dirs {
			s.enter(e, dir)
		}
	}
	if len(words) == 0 {
		return
	}
	name, args := filepath.Base(words[0]), words[1:]
	switch name {
	case "cd", "pushd":
		s.changeDir(e, args)
		return
	case "popd":
		e.known = false
		return
	case "bash", "sh", "zsh", "dash":
		if at := slices.IndexFunc(args, func(arg string) bool {
			return strings.HasPrefix(arg, "-") && !strings.HasPrefix(arg, "--") && strings.HasSuffix(arg, "c")
		}); at >= 0 && at+1 < len(args) {
			s.script(args[at+1], e.sub(), depth+1)
			return
		}
	case "eval":
		s.script(strings.Join(args, " "), e, depth+1)
		return
	case "git":
		s.git(e, args)
	default:
		s.utility(e, name, args)
	}
	s.ran(c, e, words)
}

func (s *scanner) changeDir(e *env, args []string) {
	args = slices.DeleteFunc(slices.Clone(args), func(arg string) bool { return arg == "--" || arg == "-P" || arg == "-L" })
	if len(args) != 1 {
		e.known = false
		return
	}
	s.enter(e, args[0])
}

func (s *scanner) enter(e *env, dir string) {
	e.dir, e.known = e.absolute(dir)
	if info, err := os.Stat(e.dir); e.known && (err != nil || !info.IsDir()) {
		e.doubt, s.acted = true, true // It fails, or an earlier command creates it.
	}
}

// operands splits args into flags and operands. valueFlags names the flags
// whose value is the next word; that value goes to values.
func operands(args []string, valueFlags string) (flags, rest []string, values map[string]string) {
	values = map[string]string{}
	for i := 0; i < len(args); i++ {
		arg := args[i]
		switch {
		case arg == "--":
			return flags, append(rest, args[i+1:]...), values
		case !strings.HasPrefix(arg, "-") || arg == "-":
			rest = append(rest, arg)
		case endsInExpressionFlag(arg, valueFlags) && i+1 < len(args):
			flags = append(flags, arg)
			i++
			values["-e"] = args[i]
		case slices.Contains(strings.Fields(valueFlags), arg) && i+1 < len(args):
			flags = append(flags, arg)
			i++
			values[arg] = args[i]
		default:
			flags = append(flags, arg)
			if name, value, ok := strings.Cut(arg, "="); ok {
				values[name] = value
			}
		}
	}
	return flags, rest, values
}

// endsInExpressionFlag reports a cluster such as -pe or -ne, whose e takes the
// next word. After an i the e is the in-place suffix instead.
func endsInExpressionFlag(arg, valueFlags string) bool {
	return len(arg) > 2 && arg[1] != '-' && strings.HasSuffix(arg, "e") && !strings.Contains(arg, "i") && strings.HasPrefix(valueFlags, "-e")
}

func hasShortFlag(flags []string, letter byte) bool {
	return slices.ContainsFunc(flags, func(flag string) bool {
		return len(flag) > 1 && flag[0] == '-' && flag[1] != '-' && strings.IndexByte(flag, letter) > 0
	})
}

func (s *scanner) utility(e *env, name string, args []string) {
	switch name {
	case "tee":
		_, files, _ := operands(args, "")
		s.through(e, files...)
	case "rm", "unlink":
		_, files, _ := operands(args, "")
		s.file(e, files...)
	case "rmdir", "mkdir":
		_, files, _ := operands(args, "-m")
		s.add(e, Write{Dir: true}, files...)
	case "touch":
		_, files, _ := operands(args, "-d -t -r")
		s.through(e, files...)
	case "truncate":
		_, files, _ := operands(args, "-s -r")
		s.through(e, files...)
	case "cp", "mv", "ln", "install":
		s.copy(e, name, args)
	case "sed", "gsed":
		s.sed(e, args)
	case "perl":
		if flags, files, values := operands(args, "-e -E"); hasInPlace(flags) {
			if !hasExpression(values) && len(files) > 0 {
				files = files[1:] // the program, or the file holding it
			}
			s.file(e, files...)
		}
	case "dd":
		for _, arg := range args {
			if file, ok := strings.CutPrefix(arg, "of="); ok {
				s.through(e, file)
			}
		}
	case "patch":
		s.patch(e, args)
	}
}

// patch writes the file it names, or whatever its input names.
func (s *scanner) patch(e *env, args []string) {
	flags, files, values := operands(args, "-i --input -o --output -d --directory -B -Y -z -D -F -g -r -V -p")
	if slices.Contains(flags, "--dry-run") {
		return
	}
	at := e.sub()
	for _, flag := range []string{"-d", "--directory"} {
		if dir, ok := values[flag]; ok {
			at.dir, at.known = at.absolute(dir)
		}
	}
	for _, flag := range []string{"-o", "--output"} {
		if file, ok := values[flag]; ok {
			s.through(at, file)
			return
		}
	}
	if len(files) > 0 {
		s.file(at, files[0])
		return
	}
	s.tree(at)
}

func (s *scanner) tree(e *env) {
	if e.known {
		s.writes = append(s.writes, Write{Path: e.dir, Tree: true})
	}
}

// hasInPlace reports a -i flag, alone, with a suffix, or in a cluster such as
// -pi. In a cluster, letters after an e belong to that flag's value.
func hasInPlace(flags []string) bool {
	return slices.ContainsFunc(flags, func(flag string) bool {
		if strings.HasPrefix(flag, "--") {
			return flag == "--in-place" || strings.HasPrefix(flag, "--in-place=")
		}
		cluster, _, _ := strings.Cut(flag[1:], "e")
		return strings.Contains(cluster, "i")
	})
}

// hasExpression reports a program given by flag rather than as an operand.
func hasExpression(values map[string]string) bool {
	return slices.ContainsFunc([]string{"-e", "-E", "-f", "--expression", "--file"}, func(flag string) bool {
		_, ok := values[flag]
		return ok
	})
}

func (s *scanner) sed(e *env, args []string) {
	flags, files, values := operands(args, "-e -f --expression --file")
	if !hasInPlace(flags) {
		return
	}
	// BSD sed takes the backup suffix as a separate, often empty, word.
	files = slices.DeleteFunc(slices.Clone(files), func(file string) bool { return file == "" })
	if !hasExpression(values) && len(files) > 0 {
		files = files[1:] // the sed program
	}
	s.add(e, Write{Follows: slices.Contains(flags, "--follow-symlinks")}, files...)
}

func (s *scanner) copy(e *env, name string, args []string) {
	flags, files, values := operands(args, "-t -S -m -o -g --target-directory --suffix --mode")
	if name == "install" && hasShortFlag(flags, 'd') {
		s.add(e, Write{Dir: true}, files...)
		return
	}
	// cp opens an existing target; the others replace it.
	kind := Write{Follows: name == "cp" && !slices.Contains(flags, "--remove-destination")}
	target, hasTarget := values["-t"]
	if !hasTarget {
		target, hasTarget = values["--target-directory"]
	}
	sources := files
	if !hasTarget {
		if len(files) < 2 {
			return
		}
		sources, target = files[:len(files)-1], files[len(files)-1]
	}
	if name == "mv" {
		s.file(e, sources...)
	}
	path, ok := e.absolute(target)
	if !ok {
		return
	}
	info, err := os.Stat(path)
	if !hasTarget && !strings.HasSuffix(target, "/") && (err != nil || !info.IsDir()) {
		s.add(e, kind, path)
		return
	}
	for _, source := range sources {
		s.add(e, kind, filepath.Join(path, filepath.Base(source)))
	}
}

// gitTreeCommands change files of the worktree they run in.
var gitTreeCommands = []string{"apply", "am", "checkout", "cherry-pick", "clean", "merge", "pull", "rebase", "reset", "revert", "stash", "switch"}

func (s *scanner) git(e *env, args []string) {
	at := e.sub()
	for len(args) > 0 && strings.HasPrefix(args[0], "-") {
		flag := args[0]
		args = args[1:]
		if (flag == "-C" || flag == "-c" || flag == "--git-dir" || flag == "--work-tree" || flag == "--namespace") && len(args) > 0 {
			if flag == "-C" || flag == "--work-tree" {
				at.dir, at.known = at.absolute(args[0])
			}
			args = args[1:]
		}
	}
	if len(args) == 0 || !at.known {
		return
	}
	command, args := args[0], args[1:]
	switch command {
	case "restore":
		s.restore(at, args)
	case "rm":
		flags, files, _ := operands(args, "")
		if slices.Contains(flags, "--cached") || slices.Contains(flags, "--dry-run") || slices.Contains(flags, "-n") {
			return
		}
		s.pathspecs(at, Write{Removes: true}, files)
	case "mv":
		s.copy(at, "mv", args)
	default:
		if !slices.Contains(gitTreeCommands, command) || gitKeepsFiles(command, args) {
			return
		}
		if command == "checkout" {
			s.checkout(at, args)
			return
		}
		if files := gitPathOperands(command, args); len(files) > 0 {
			s.pathspecs(at, Write{}, files)
			return
		}
		s.tree(at)
	}
}

// pathspecs records a write per path operand of a git command. One with magic,
// such as :/, may select anything: it counts as the whole directory.
func (s *scanner) pathspecs(e *env, kind Write, files []string) {
	for _, file := range files {
		if strings.HasPrefix(file, ":") {
			file = "."
		}
		s.add(e, kind, file)
	}
}

// gitPathOperands returns the paths a tree command is limited to, or none when
// it may change any file.
func gitPathOperands(command string, args []string) []string {
	switch command {
	case "clean":
		_, files, _ := operands(args, "-e --exclude")
		return files
	case "stash":
		// Flags alone, or a bare --, mean push too.
		if len(args) > 0 && (args[0] == "push" || strings.HasPrefix(args[0], "-")) {
			_, files, _ := operands(args, "-m --message")
			return slices.DeleteFunc(files, func(file string) bool { return file == "push" })
		}
	}
	return nil
}

// checkout tells `git checkout [<tree>] [--] <file>...` from a switch of
// branches. Without --, git takes the first operand for a revision if it names
// one. A file that is there settles it, since git refuses the ambiguity.
func (s *scanner) checkout(e *env, args []string) {
	fromIndex := Write{Restores: true}
	if at := slices.Index(args, "--"); at >= 0 && at+1 < len(args) {
		if _, before, _ := operands(args[:at], "-b -B --orphan"); len(before) > 0 {
			fromIndex.RestoreSource = before[0]
		}
		s.pathspecs(e, fromIndex, args[at+1:])
		return
	}
	flags, rest, _ := operands(args, "-b -B --orphan")
	if len(rest) == 0 || slices.ContainsFunc(flags, func(flag string) bool {
		return slices.Contains([]string{"-b", "-B", "--orphan", "--detach", "-d"}, flag)
	}) {
		s.tree(e)
		return
	}
	first, ok := e.absolute(rest[0])
	if _, err := os.Lstat(first); ok && err == nil || strings.HasPrefix(rest[0], ":") || strings.ContainsAny(rest[0], "*?[") {
		s.pathspecs(e, fromIndex, rest) // No revision holds a wildcard.
		return
	}
	alternative := func(kind Write, files []string) []Write {
		sub := &scanner{getenv: s.getenv}
		sub.pathspecs(e, kind, files)
		return sub.writes
	}
	s.writes = append(s.writes, Write{Path: e.dir, Tree: true, Checkout: &Checkout{
		Operand:    rest[0],
		AsRevision: alternative(Write{Restores: true, RestoreSource: rest[0]}, rest[1:]),
		AsFiles:    alternative(fromIndex, rest),
	}})
}

func (s *scanner) restore(e *env, args []string) {
	flags, files, values := operands(args, "-s --source")
	if (slices.Contains(flags, "--staged") || hasShortFlag(flags, 'S')) && !slices.Contains(flags, "--worktree") && !hasShortFlag(flags, 'W') {
		return
	}
	source := values["--source"]
	if source == "" && (slices.Contains(flags, "--staged") || hasShortFlag(flags, 'S')) {
		source = "HEAD" // git's default once the index is restored too
	}
	if short, ok := values["-s"]; ok {
		source = short
	}
	for _, flag := range flags {
		// In a cluster such as -SWs or -sHEAD, s takes what follows it.
		if at := strings.IndexByte(flag, 's'); at > 0 && len(flag) > 2 && flag[1] != '-' {
			if source = flag[at+1:]; source == "" {
				source = Unresolved
			}
		}
	}
	s.pathspecs(e, Write{Restores: true, RestoreSource: source}, files)
}

// gitKeepsFiles reports the forms of a tree command that change no file, and
// the ones that only end an interrupted operation.
func gitKeepsFiles(command string, args []string) bool {
	has := func(flags ...string) bool {
		return slices.ContainsFunc(args, func(arg string) bool { return slices.Contains(flags, arg) })
	}
	switch command {
	case "rebase", "merge", "cherry-pick", "revert", "am":
		return has("--abort", "--quit")
	case "reset":
		return !has("--hard", "--merge", "--keep")
	case "apply":
		return has("--check", "--stat", "--numstat", "--summary", "--cached")
	case "clean":
		return has("-n", "--dry-run") || slices.ContainsFunc(args, func(arg string) bool {
			return strings.HasPrefix(arg, "-") && !strings.HasPrefix(arg, "--") && strings.Contains(arg, "n")
		})
	case "stash":
		return len(args) > 0 && slices.Contains([]string{"list", "show", "create", "store", "drop"}, args[0])
	}
	return has("-h", "--help")
}
