package main

import (
	"bytes"
	"context"
	"strings"
	"testing"
)

func TestRequiredExplicitPublicationArguments(t *testing.T) {
	identity := []string{"-tenant", "tenant", "-version", "version", "-operation", "op"}
	for _, args := range [][]string{
		nil,
		identity,
		append(append([]string{}, identity...), "-expected-generation", "-1"),
		{"-tenant", "tenant", "-version", "version", "-expected-generation", "0"},
		append(append([]string{}, identity...), "-expected-generation", "0", "extra"),
	} {
		var out, errOut bytes.Buffer
		if code := run(context.Background(), args, "secret-reader", "secret-publisher", &out, &errOut); code != 2 || out.Len() != 0 {
			t.Fatalf("args %v produced exit %d and output %q", args, code, out.String())
		}
	}
}

func TestFailedRequestDoesNotDiscloseDSNs(t *testing.T) {
	var out, errOut bytes.Buffer
	args := []string{"-tenant", "tenant", "-version", "invalid", "-operation", "op", "-expected-generation", "0"}
	code := run(context.Background(), args, "secret-reader", "secret-publisher", &out, &errOut)
	if code != 1 || out.Len() != 0 || strings.Contains(errOut.String(), "secret") {
		t.Fatalf("unexpected failure response: %d %q %q", code, out.String(), errOut.String())
	}
}
