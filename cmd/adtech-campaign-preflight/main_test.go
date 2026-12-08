package main

import (
	"bytes"
	"context"
	"testing"
)

func TestRunRejectsIncompleteArguments(t *testing.T) {
	for _, args := range [][]string{nil, {"-tenant", "t"}, {"-version", "v"}, {"-tenant", "t", "-version", "v", "extra"}} {
		var out, stderr bytes.Buffer
		if code := run(context.Background(), args, "invalid-config", "invalid-source", &out, &stderr); code != 2 || out.Len() != 0 {
			t.Fatalf("args %v: exit=%d stdout=%q", args, code, out.String())
		}
	}
}

func TestRunDoesNotDiscloseDSN(t *testing.T) {
	var out, stderr bytes.Buffer
	code := run(context.Background(), []string{"-tenant", "t", "-version", "invalid"}, "secret-config", "secret-source", &out, &stderr)
	if code != 1 || out.Len() != 0 || stderr.String() != "campaign preflight failed; no report available\n" {
		t.Fatalf("exit=%d stdout=%q stderr=%q", code, out.String(), stderr.String())
	}
}
