package envfile

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"testing"
)

func TestParseOK(t *testing.T) {
	cases := []struct {
		name string
		in   string
		want map[string]string
	}{
		{"plain", "A=1\nB=two", map[string]string{"A": "1", "B": "two"}},
		{"spaces around", "A = 1 \n", map[string]string{"A": "1"}},
		{"export", "export A=1\nexport\tB=2\n", map[string]string{"A": "1", "B": "2"}},
		{"empty value", "A=\nB=  \n", map[string]string{"A": "", "B": ""}},
		{"comments and blanks", "# c\n\n  # c2\nA=1\n", map[string]string{"A": "1"}},
		{"inline comment", "A=x # c\nB=x#y\nC=\t#c\n", map[string]string{"A": "x", "B": "x#y", "C": ""}},
		{"single quotes", "A='a b # $X \\n'\n", map[string]string{"A": `a b # $X \n`}},
		{"double quotes", `A="a \"b\" \\ \n\r\t \q # $X"` + "\n", map[string]string{"A": "a \"b\" \\ \n\r\t \\q # $X"}},
		{"after quote", "A=\"x\"  # c\nB='y'   \n", map[string]string{"A": "x", "B": "y"}},
		{"literal dollar and backslash", "A=$HOME\\x\n", map[string]string{"A": `$HOME\x`}},
		{"crlf", "A=1\r\nB=\"2\"\r\n", map[string]string{"A": "1", "B": "2"}},
		{"bom", "\xef\xbb\xbfA=1\n", map[string]string{"A": "1"}},
		{"duplicates", "A=1\nA=2\n", map[string]string{"A": "2"}},
		{"empty", "", map[string]string{}},
	}
	for _, c := range cases {
		got, err := Parse(strings.NewReader(c.in))
		if err != nil {
			t.Errorf("%s: %v", c.name, err)
			continue
		}
		if !reflect.DeepEqual(got, c.want) {
			t.Errorf("%s: got %q want %q", c.name, got, c.want)
		}
	}
}

func TestParseErrors(t *testing.T) {
	cases := []struct {
		name, in string
		line     int
		key      string
		msg      string
		secret   string
	}{
		{"no equals", "A=1\nSECRETWORD\n", 2, "", "expected '='", "SECRETWORD"},
		{"bad key", "1A=SECRETVAL\n", 1, "", "invalid key", "SECRETVAL"},
		{"unterminated double", "A=1\nB=1\nTOK=\"SECRETVAL\n", 3, "TOK", "unterminated quoted value", "SECRETVAL"},
		{"unterminated single", "TOK='SECRETVAL\n", 1, "TOK", "unterminated quoted value", "SECRETVAL"},
		{"trailing escape", "TOK=\"SECRETVAL\\\n", 1, "TOK", "unterminated quoted value", "SECRETVAL"},
		{"garbage after quote", "TOK=\"abc\" SECRETVAL\n", 1, "TOK", "unexpected characters", "SECRETVAL"},
		{"garbage after single", "TOK='abc'SECRETVAL\n", 1, "TOK", "unexpected characters", "SECRETVAL"},
		{"bad key after export", "export =SECRETVAL\n", 1, "", "invalid key", "SECRETVAL"},
	}
	for _, c := range cases {
		_, err := Parse(strings.NewReader(c.in))
		var pe *ParseError
		if !errors.As(err, &pe) {
			t.Errorf("%s: want ParseError, got %v", c.name, err)
			continue
		}
		if pe.Line != c.line || pe.Key != c.key || !strings.Contains(pe.Msg, c.msg) {
			t.Errorf("%s: got %+v", c.name, pe)
		}
		if strings.Contains(err.Error(), c.secret) || strings.Contains(err.Error(), "abc") {
			t.Errorf("%s: error leaks a value: %q", c.name, err.Error())
		}
	}
	_, err := Parse(strings.NewReader("A=1\nB=\"x"))
	if err == nil || !strings.HasPrefix(err.Error(), "line 2: unterminated quoted value") {
		t.Errorf("message: %v", err)
	}
}

func TestSizeLimit(t *testing.T) {
	ok := "A=" + strings.Repeat("x", MaxSize-3) + "\n" // exactly MaxSize bytes
	if len(ok) != MaxSize {
		t.Fatalf("len %d", len(ok))
	}
	if _, err := Parse(strings.NewReader(ok)); err != nil {
		t.Fatalf("limit size: %v", err)
	}
	big := ok + "B=1"
	if _, err := Parse(strings.NewReader(big)); err == nil || !strings.Contains(err.Error(), "file too large") {
		t.Fatalf("reader: %v", err)
	}
	p := filepath.Join(t.TempDir(), "big.env")
	if err := os.WriteFile(p, []byte(big), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := Load(p); err == nil || !strings.Contains(err.Error(), "file too large") {
		t.Fatalf("load: %v", err)
	}
}

func TestLoad(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, ".env")
	if err := os.WriteFile(p, []byte("A=1\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	f, err := Load(p)
	if err != nil || f.Vars["A"] != "1" || f.BroadPerms {
		t.Fatalf("0600: %+v %v", f, err)
	}

	if _, err := Load(filepath.Join(dir, "missing")); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("missing: %v", err)
	}
	if _, err := Load(dir); err == nil || !strings.Contains(err.Error(), "not a regular file") {
		t.Errorf("dir: %v", err)
	}
	bad := filepath.Join(dir, "bad.env")
	if err := os.WriteFile(bad, []byte("TOK=\"SECRETVAL\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	_, err = Load(bad)
	var pe *ParseError
	if !errors.As(err, &pe) || strings.Contains(err.Error(), "SECRETVAL") {
		t.Errorf("bad: %v", err)
	}
}

func TestPermissions(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("no Unix permission bits on Windows")
	}
	p := filepath.Join(t.TempDir(), ".env")
	if err := os.WriteFile(p, []byte("A=1\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(p, 0o644); err != nil {
		t.Fatal(err)
	}
	f, err := Load(p)
	if err != nil || !f.BroadPerms {
		t.Fatalf("0644: %+v %v", f, err)
	}
	if err := os.Chmod(p, 0o600); err != nil {
		t.Fatal(err)
	}
	if f, err = Load(p); err != nil || f.BroadPerms {
		t.Fatalf("0600: %+v %v", f, err)
	}
}
