// Package envfile parses and loads small .env files (KEY=VALUE lines).
//
// It deliberately supports no variable interpolation and no multi-line
// values. Errors never contain values or fragments of file lines.
package envfile

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
)

// MaxSize is the largest accepted file size in bytes.
const MaxSize = 64 << 10

// ParseError describes a problem on one line. It never contains the value.
type ParseError struct {
	Line int    // 1-based line number
	Key  string // set only if a valid "KEY=" was reached
	Msg  string
}

func (e *ParseError) Error() string {
	if e.Key != "" {
		return fmt.Sprintf("line %d: %s (key %s)", e.Line, e.Msg, e.Key)
	}
	return fmt.Sprintf("line %d: %s", e.Line, e.Msg)
}

// File is the result of Load.
type File struct {
	Vars map[string]string
	// BroadPerms is true if the file is accessible by group or others
	// (Unix only; always false on Windows).
	BroadPerms bool
}

// Load reads and parses the file at path. A missing file yields an error
// that satisfies errors.Is(err, fs.ErrNotExist).
func Load(path string) (*File, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil {
		return nil, err
	}
	if !fi.Mode().IsRegular() {
		return nil, fmt.Errorf("%s: not a regular file", path)
	}
	vars, err := Parse(f)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	return &File{Vars: vars, BroadPerms: broadPerms(fi)}, nil
}

// Parse reads at most MaxSize bytes from r and returns the variables.
// For duplicate keys the last one wins.
func Parse(r io.Reader) (map[string]string, error) {
	data, err := io.ReadAll(io.LimitReader(r, MaxSize+1))
	if err != nil {
		return nil, err
	}
	if len(data) > MaxSize {
		return nil, errors.New("file too large")
	}
	data = bytes.TrimPrefix(data, []byte("\xef\xbb\xbf"))
	vars := make(map[string]string)
	for i, line := range strings.Split(string(data), "\n") {
		key, val, err := parseLine(strings.TrimSuffix(line, "\r"))
		if err != nil {
			err.Line = i + 1
			return nil, err
		}
		if key != "" {
			vars[key] = val
		}
	}
	return vars, nil
}

func isBlank(c byte) bool { return c == ' ' || c == '\t' }

func skipBlank(s string) string { return strings.TrimLeft(s, " \t") }

func isKeyStart(c byte) bool {
	return c == '_' || (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z')
}

func isKeyChar(c byte) bool { return isKeyStart(c) || (c >= '0' && c <= '9') }

// parseLine returns an empty key for lines without an assignment.
func parseLine(line string) (key, val string, perr *ParseError) {
	s := skipBlank(line)
	if s == "" || s[0] == '#' {
		return "", "", nil
	}
	if strings.HasPrefix(s, "export") && len(s) > 6 && isBlank(s[6]) {
		s = skipBlank(s[6:])
	}
	if s == "" || !isKeyStart(s[0]) {
		return "", "", &ParseError{Msg: "invalid key"}
	}
	n := 1
	for n < len(s) && isKeyChar(s[n]) {
		n++
	}
	key = s[:n]
	s = skipBlank(s[n:])
	if s == "" || s[0] != '=' {
		return "", "", &ParseError{Msg: "expected '=' after key"}
	}
	s = skipBlank(s[1:])

	fail := func(msg string) (string, string, *ParseError) {
		return "", "", &ParseError{Key: key, Msg: msg}
	}
	switch {
	case s != "" && s[0] == '\'':
		end := strings.IndexByte(s[1:], '\'')
		if end < 0 {
			return fail("unterminated quoted value")
		}
		val = s[1 : 1+end]
		s = s[2+end:]
	case s != "" && s[0] == '"':
		var b strings.Builder
		i := 1
		closed := false
		for i < len(s) {
			c := s[i]
			if c == '"' {
				closed = true
				i++
				break
			}
			if c == '\\' && i+1 < len(s) {
				switch s[i+1] {
				case '"':
					b.WriteByte('"')
				case '\\':
					b.WriteByte('\\')
				case 'n':
					b.WriteByte('\n')
				case 'r':
					b.WriteByte('\r')
				case 't':
					b.WriteByte('\t')
				default:
					b.WriteByte('\\')
					b.WriteByte(s[i+1])
				}
				i += 2
				continue
			}
			b.WriteByte(c)
			i++
		}
		if !closed {
			return fail("unterminated quoted value")
		}
		val = b.String()
		s = s[i:]
	default:
		// Unquoted: up to an inline comment ("#" after a blank) or the end.
		end := len(s)
		for i := 0; i < len(s); i++ {
			if s[i] == '#' && (i == 0 || isBlank(s[i-1])) {
				end = i
				break
			}
		}
		return key, strings.TrimRight(s[:end], " \t"), nil
	}
	rest := skipBlank(s)
	if rest != "" && rest[0] != '#' {
		return fail("unexpected characters after quoted value")
	}
	return key, val, nil
}
