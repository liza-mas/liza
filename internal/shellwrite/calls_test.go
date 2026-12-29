package shellwrite

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestCalls(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, "sub", "deep"), 0o755); err != nil {
		t.Fatal(err)
	}
	// Each call reads "<directory>: <words>", then what qualifies it.
	for _, tc := range []struct{ command, want string }{
		{"check a", ".: check a"},
		{"X=1 check a", ".: check a"},
		{"cd sub && check", "sub: check"},
		{"cd sub; cd deep; check", "sub/deep: check"},
		{"(cd sub && check); check", "sub: check, .: check later"},
		{"X=1; export Y=2; check", ".: check"},
		{"check | tail -5", ".: check, .: tail -5 later fed"},
		{"check 2>&1 > log.txt", ".: check"},
		{"D=sub; cd $D && check $D", "sub: check sub"},
		// Wrappers, strings and substitutions.
		{"rtk timeout 60 env A=1 check a", ".: check a"},
		{"env -C sub check a", "sub: check a"},
		{"env --chdir=sub A=1 check a", "sub: check a"},
		{"env -C missing check a", "?: check a later"},
		{"env -C sub check; check", "sub: check, .: check later"},
		{"bash -c 'cd sub && check'", "sub: check"},
		{"bash run.sh", ".: bash run.sh"},
		{"command check a", ".: check a"},
		{"command -p check a", ".: check a"},
		{"command -v check && check", ".: command -v check, .: check later"},
		{"rtk command -pV check", ".: command -pV check"},
		{"check $(list)", ".: list, .: check ? later"},
		// Something came first, or decides whether the call runs.
		{"false && check", ".: false, .: check later"},
		{"one; check", ".: one, .: check later"},
		{"[[ -d sub ]] && check", ".: check later"},
		{"if one; then check; fi", ".: one later, .: check later"},
		{"for f in a; do check $f; done", ".: check a later"},
		{"f() { check; }", ".: check later"},
		{"cd sub || check", "?: check later"},
		// A change of directory that may not have happened.
		{"cd missing && check", "?: check later"},
		{"one && cd sub && check", ".: one, sub: check later"},
		{"one && cd sub; check", ".: one, ?: check later"},
		{"if one; then cd sub; check; fi; check", ".: one later, sub: check later, ?: check later"},
		{"one || cd sub; check", ".: one, ?: check later"},
		{"cd \"$NOWHERE\"; check", "?: check"},
		// Input a program could be read from.
		{"check <<'E'\nx\nE", ".: check fed"},
		{"check < in.txt", ".: check fed"},
		{"check < /dev/null", ".: check"},
		{"one | check", ".: one, .: check later fed"},
		{"check 'unterminated", ""},
	} {
		var got []string
		for _, call := range Calls(tc.command, dir, func(string) string { return "" }, nil) {
			at := "?"
			if call.DirKnown {
				at, _ = filepath.Rel(dir, call.Dir)
				at = filepath.ToSlash(at)
			}
			line := at + ": " + strings.ReplaceAll(strings.Join(call.Args, " "), Unresolved, "?")
			if !call.First {
				line += " later"
			}
			if call.Stdin {
				line += " fed"
			}
			got = append(got, line)
		}
		if got := strings.Join(got, ", "); got != tc.want {
			t.Errorf("%q: got %q, want %q", tc.command, got, tc.want)
		}
	}
}

// A call names the files its command line writes before it or alongside it.
func TestCallsNameTheWritesTheyMaySee(t *testing.T) {
	t.Parallel()
	for command, want := range map[string]string{
		"check":                         "",
		"check 2>&1":                    "",
		"check < in.txt":                "",
		"check > out.txt":               "/w/out.txt",
		"check >> out.txt 2> err.txt":   "/w/out.txt /w/err.txt",
		"check &> /abs/log":             "/abs/log",
		"> out.txt; check":              "/w/out.txt",
		": > out.txt && check":          "/w/out.txt",
		"{ check; } > out.txt":          "/w/out.txt",
		"check | tee out.txt":           "/w/out.txt",
		"check | tail -3 | tee out.txt": "/w/out.txt",
		"check | tail -3 > out.txt":     "/w/out.txt",
		"check; tail -3 > out.txt":      "",
		"check > \"$LOG\"":              "?",
		"check | tee \"$LOG\"":          "?",
	} {
		for _, call := range Calls(command, "/w", func(string) string { return "" }, nil) {
			if call.Args[0] != "check" {
				continue
			}
			var got []string
			for _, write := range call.Writes {
				got = append(got, filepath.ToSlash(write.Path))
			}
			if call.WritesUnknown {
				got = append(got, "?")
			}
			if got := strings.Join(got, " "); got != want {
				t.Errorf("%q: the check sees writes to %q, want %q", command, got, want)
			}
		}
	}
}

// A carrier's words are replaced by those it runs, with the text kept whole.
func TestCallsLookThroughACarrier(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	carried := func(args []string) []string {
		if at := slices.Index(args, "--"); len(args) > 0 && args[0] == "carry" && at > 0 {
			return args[at+1:]
		}
		return nil
	}
	for command, want := range map[string]string{
		"carry -x -- env A=1 check a":   "check a",
		"carry -- carry -- check a":     "check a",
		"carry -- sh -c 'A=1 check a'":  "check a",
		"carry status":                  "carry status",
		"timeout 5 carry -x -- check a": "check a",
	} {
		calls := Calls(command, dir, func(string) string { return "" }, carried)
		if len(calls) != 1 || strings.Join(calls[0].Args, " ") != want || !calls[0].First {
			t.Errorf("%q: got %+v, want one first call %q", command, calls, want)
		}
		if len(calls) == 1 && !strings.Contains(command, "sh -c") && calls[0].Text != command {
			t.Errorf("%q: text %q", command, calls[0].Text)
		}
	}
}
