package shellwrite

import (
	"path/filepath"
	"strings"
)

// wrapperOperands are commands that run another command, with how many of their
// own operands come first.
var wrapperOperands = map[string]int{"rtk": 0, "command": 0, "exec": 0, "nohup": 0, "time": 0, "env": 0, "nice": 0, "stdbuf": 0, "sudo": 0, "builtin": 0, "timeout": 1, "xargs": 0}

// wrapperValueFlags are wrapper flags whose value is the next word.
var wrapperValueFlags = map[string]bool{"-n": true, "-k": true, "-s": true, "-u": true, "-I": true, "-P": true, "-L": true}

// unwrapped strips wrappers such as rtk, env or timeout and returns the program
// they run with its arguments, and the directories env -C moves to first.
func unwrapped(args []string) (words, dirs []string) {
	for len(args) > 0 {
		name := filepath.Base(args[0])
		operands, wrapper := wrapperOperands[name]
		if !wrapper {
			return args, dirs
		}
		if name == "command" && looksUp(args[1:]) {
			return args, dirs
		}
		args = args[1:]
		if name == "rtk" && len(args) > 0 && args[0] == "proxy" {
			args = args[1:]
		}
		for len(args) > 0 && (strings.HasPrefix(args[0], "-") || (name == "env" && strings.Contains(args[0], "="))) {
			if name == "env" {
				if dir, width := chdirOption(args); width > 0 {
					dirs = append(dirs, dir)
					args = args[width:]
					continue
				}
			}
			if wrapperValueFlags[args[0]] && len(args) > 1 {
				args = args[1:]
			}
			args = args[1:]
		}
		args = args[min(operands, len(args)):]
	}
	return nil, dirs
}

// looksUp reports the options of command -v and -V, which describe a program
// instead of running it.
func looksUp(args []string) bool {
	for _, arg := range args {
		if !strings.HasPrefix(arg, "-") || arg == "--" {
			return false
		}
		if strings.ContainsAny(arg, "vV") {
			return true
		}
	}
	return false
}

// chdirOption reads env's change of directory at the start of args and returns
// the number of words it takes, 0 for another option.
func chdirOption(args []string) (dir string, width int) {
	if dir, ok := strings.CutPrefix(args[0], "--chdir="); ok {
		return dir, 1
	}
	if (args[0] == "-C" || args[0] == "--chdir") && len(args) > 1 {
		return args[1], 2
	}
	if dir, ok := strings.CutPrefix(args[0], "-C"); ok && dir != "" {
		return dir, 1
	}
	return "", 0
}
