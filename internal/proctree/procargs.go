package proctree

import (
	"bytes"
	"encoding/binary"
	"errors"
)

// parseArgs reads the layout of kern.procargs2: the argument count, the program's path, NUL
// padding, the arguments and then the environment, each ended by NUL.
func parseArgs(raw []byte) ([]string, error) {
	short := errors.New("kern.procargs2: cut short")
	if len(raw) < 4 {
		return nil, short
	}
	argc := int(binary.NativeEndian.Uint32(raw))
	_, rest, ok := bytes.Cut(raw[4:], []byte{0})
	if !ok {
		return nil, short
	}
	rest = bytes.TrimLeft(rest, "\x00")
	for range argc {
		if _, rest, ok = bytes.Cut(rest, []byte{0}); !ok {
			return nil, short
		}
	}
	var env []string
	for {
		var entry []byte
		entry, rest, ok = bytes.Cut(rest, []byte{0})
		if !ok || len(entry) == 0 {
			return env, nil
		}
		env = append(env, string(entry))
	}
}
