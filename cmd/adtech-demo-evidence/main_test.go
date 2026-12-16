package main

import (
	"bytes"
	"context"
	"strings"
	"testing"
)

func TestEvidenceCLIRejectsInvalidCommands(t *testing.T) {
	for _, args := range [][]string{nil, {"reset"}, {"budget", "other"}, {"trade"}, {"trade", "a"}, {"trade", "a", "i", "other"}} {
		var out, errout bytes.Buffer
		if code := run(context.Background(), args, "secret", &out, &errout); code != 2 || out.Len() != 0 || strings.Contains(errout.String(), "secret") {
			t.Fatalf("unexpected invalid-command response: %d %q %q", code, out.String(), errout.String())
		}
	}
}

func TestEvidenceCLIHelpAndMissingConnection(t *testing.T) {
	var out, errout bytes.Buffer
	if code := run(context.Background(), []string{"--help"}, "", &out, &errout); code != 0 || !strings.Contains(out.String(), "trade AUCTION_ID IMPRESSION_ID") || errout.Len() != 0 {
		t.Fatal("help must not require a database")
	}
	out.Reset()
	if code := run(context.Background(), []string{"budget"}, "", &out, &errout); code != 2 || out.Len() != 0 {
		t.Fatal("missing connection must fail closed")
	}
}

func TestEvidenceCLICanceledReadDoesNotLeakConnection(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	var out, errout bytes.Buffer
	const dsn = "postgres://user:secret@127.0.0.1:1/db?sslmode=disable"
	if code := run(ctx, []string{"budget"}, dsn, &out, &errout); code != 1 || out.Len() != 0 || strings.Contains(errout.String(), "secret") {
		t.Fatalf("unexpected canceled response: %d %q %q", code, out.String(), errout.String())
	}
}
