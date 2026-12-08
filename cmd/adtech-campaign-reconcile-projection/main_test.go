package main

import (
	"bytes"
	"context"
	"strings"
	"testing"
)

func TestExplicitProjectionIdentity(t *testing.T) {
	dsns := [5]string{"secret-reader", "secret-registry", "secret-controller", "secret-installer", "secret-verifier"}
	valid := []string{"-tenant", "tenant", "-version", "snapshot", "-runtime-version", "runtime", "-generation", "1"}
	for _, args := range [][]string{nil, valid[:6], valid[:4], append(append([]string{}, valid...), "-generation", "0"), append(append([]string{}, valid...), "extra")} {
		var out, errOut bytes.Buffer
		if code := run(context.Background(), args, dsns, &out, &errOut); code != 2 || out.Len() != 0 {
			t.Fatalf("args %v returned %d, output %q", args, code, out.String())
		}
	}
	for i := range dsns {
		missing := dsns
		missing[i] = ""
		var out, errOut bytes.Buffer
		if code := run(context.Background(), valid, missing, &out, &errOut); code != 2 || out.Len() != 0 {
			t.Fatalf("missing capability %d returned %d, output %q", i, code, out.String())
		}
	}
	var out, errOut bytes.Buffer
	if code := run(context.Background(), valid, dsns, &out, &errOut); code != 1 || out.Len() != 0 || strings.Contains(errOut.String(), "secret") {
		t.Fatalf("unsafe failure: %d %q %q", code, out.String(), errOut.String())
	}
}
