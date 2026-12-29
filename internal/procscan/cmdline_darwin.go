//go:build darwin

package procscan

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"

	"golang.org/x/sys/unix"
)

// platformCommandLineSource names the mechanism behind platformCommandLine, so
// a status carries how its identity was established.
const platformCommandLineSource = "kern.procargs2"

var errProcArgsIncomplete = errors.New("kern.procargs2 returned incomplete arguments")

// platformCommandLine gives the identity check a source on macOS, which has no
// procfs. The kernel answers for the user's own processes only.
func platformCommandLine(pid int) ([]string, error) {
	data, err := unix.SysctlRaw("kern.procargs2", pid)
	if err != nil {
		return nil, fmt.Errorf("read arguments of process %d: %w", pid, err)
	}
	return parseProcArgs(data)
}

// parseProcArgs reads argv from a kern.procargs2 block: a native-endian int32
// argument count, the executable path, its NUL and padding to 8 bytes, then the
// arguments, each ending in NUL. The environment follows and may hold secrets,
// so nothing past the counted arguments is ever returned. More NULs than the
// padding mean an empty argv[0], after which counting would run into the
// environment: no agent has one, so it is refused.
func parseProcArgs(data []byte) ([]string, error) {
	const countSize, alignment = 4, 8
	if len(data) < countSize {
		return nil, errProcArgsIncomplete
	}
	count := int(int32(binary.NativeEndian.Uint32(data)))
	path, rest, found := bytes.Cut(data[countSize:], []byte{0})
	if !found || count <= 0 || count > len(rest) {
		return nil, errProcArgsIncomplete
	}
	arguments := bytes.TrimLeft(rest, "\x00")
	if len(rest)-len(arguments) > alignment-1-len(path)%alignment {
		return nil, errProcArgsIncomplete
	}
	rest = arguments

	argv := make([]string, 0, count)
	for range count {
		var arg []byte
		if arg, rest, found = bytes.Cut(rest, []byte{0}); !found {
			return nil, errProcArgsIncomplete
		}
		argv = append(argv, string(arg))
	}
	return argv, nil
}
