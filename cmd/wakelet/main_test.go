package main

import (
	"bytes"
	"strings"
	"testing"
)

func runArgs(args ...string) (int, string, string) {
	var out, errb bytes.Buffer
	rc := run(args, &out, &errb)
	return rc, out.String(), errb.String()
}

func assertASCII(t *testing.T, s string) {
	t.Helper()
	for _, r := range s {
		if r > 127 {
			t.Fatalf("non-ASCII rune %q in output", r)
		}
	}
}

func TestHelp(t *testing.T) {
	rc, out, errs := runArgs("help")
	if rc != 0 || errs != "" {
		t.Fatalf("rc=%d stderr=%q", rc, errs)
	}
	for _, want := range []string{"Usage:", "--interval", "--dry-run", "Examples", "https://github.com/darmoise/wakelet"} {
		if !strings.Contains(out, want) {
			t.Errorf("help lacks %q", want)
		}
	}
	assertASCII(t, out)

	for _, flagArg := range []string{"--help", "-h"} {
		rc, out2, errs := runArgs(flagArg)
		if rc != 0 || errs != "" || out2 != out {
			t.Errorf("%s: rc=%d stderr=%q same=%v", flagArg, rc, errs, out2 == out)
		}
	}
}

func TestVersion(t *testing.T) {
	for _, a := range []string{"version", "--version"} {
		rc, out, errs := runArgs(a)
		if rc != 0 || out != "wakelet dev\n" || errs != "" {
			t.Errorf("%s: rc=%d out=%q stderr=%q", a, rc, out, errs)
		}
	}
}

func TestUsageErrors(t *testing.T) {
	cases := [][]string{{"foo"}, {"--dry-run", "help"}, {"--dry-run", "version"}}
	for _, c := range cases {
		rc, out, errs := runArgs(c...)
		if rc != 2 || out != "" || !strings.Contains(errs, "unknown command") || !strings.Contains(errs, "wakelet help") {
			t.Errorf("%v: rc=%d out=%q stderr=%q", c, rc, out, errs)
		}
		assertASCII(t, errs)
	}
	rc, out, errs := runArgs("--bogus")
	if rc != 2 || out != "" || !strings.Contains(errs, "wakelet help") {
		t.Errorf("--bogus: rc=%d out=%q stderr=%q", rc, out, errs)
	}
	assertASCII(t, errs)
}
