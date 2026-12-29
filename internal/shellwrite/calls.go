package shellwrite

import (
	"slices"

	"mvdan.cc/sh/v3/syntax"
)

// Call is one program a command line runs.
type Call struct {
	// Text is the call as written, wrappers and assignments included.
	Text string
	// Words are the words of Text, each as written.
	Words []string
	// Args are the expanded words from the program on, without the wrappers
	// around it. A word that cannot be told holds Unresolved.
	Args []string
	// Dir is the directory the program starts in, certain only with DirKnown.
	Dir      string
	DirKnown bool
	// First reports that only assignments and changes to an existing directory
	// come before the call, and that no condition, loop or function decides
	// whether it runs. Any other call may never run, or run on files an earlier
	// command changed.
	First bool
	// Stdin reports that the call is given its input by a redirection or a pipe.
	Stdin bool
	// Writes are the recognized writes made before the call or alongside it, its
	// own redirections included. WritesUnknown reports one whose path cannot be
	// told.
	Writes        []Write
	WritesUnknown bool
}

// Calls returns the programs command runs in dir, in the order they are
// written. carried looks through a program that runs another one: it returns
// that program's words, or nil when args carry none. As for Recognize, a
// command that does not parse yields nothing.
func Calls(command, dir string, getenv func(string) string, carried func(args []string) []string) []Call {
	return scan(&scanner{getenv: getenv, carried: carried}, command, dir).calls
}

// ran records a call. The shell state is the one it starts in.
func (s *scanner) ran(c *syntax.CallExpr, e *env, words []string) {
	var asWritten []string
	for _, assign := range c.Assigns {
		asWritten = append(asWritten, s.text(assign))
	}
	for _, word := range c.Args {
		asWritten = append(asWritten, s.text(word))
	}
	s.calls = append(s.calls, Call{
		Text: s.text(c), Words: asWritten, Writes: slices.Clone(s.writes), WritesUnknown: s.unsure,
		Args: words, Dir: e.dir, DirKnown: e.known && !e.doubt,
		First: !s.acted && s.guarded == 0, Stdin: s.stdin,
	})
	s.acted = true
}

func (s *scanner) text(node syntax.Node) string {
	return s.source[node.Pos().Offset():node.End().Offset()]
}

// perhaps scans statements that may not run, or run more than once. A change of
// directory they make is in doubt afterwards.
func (s *scanner) perhaps(stmts []*syntax.Stmt, e *env, depth int) {
	dir := e.dir
	s.guarded++
	s.stmts(stmts, e, depth)
	s.guarded--
	e.doubt = e.doubt || e.dir != dir
}

// andOr scans both sides of && and ||. A cd on the left holds on the right of
// &&, which runs only if it succeeded, and not on the right of ||.
func (s *scanner) andOr(c *syntax.BinaryCmd, e *env, depth int) {
	start := e.dir
	s.stmt(c.X, e, depth)
	left := e.dir
	if c.Op == syntax.AndStmt {
		s.stmt(c.Y, e, depth)
		e.chained = e.chained || e.dir != left
		return
	}
	doubt := e.doubt
	e.doubt = doubt || left != start
	s.guarded++
	s.stmt(c.Y, e, depth)
	s.guarded--
	e.doubt = doubt || e.dir != left
}

// givesInput reports a redirection that feeds the command something.
func givesInput(redirect *syntax.Redirect) bool {
	switch redirect.Op {
	case syntax.Hdoc, syntax.DashHdoc, syntax.WordHdoc:
		return true
	case syntax.RdrIn:
		return redirect.Word == nil || redirect.Word.Lit() != "/dev/null"
	}
	return false
}
