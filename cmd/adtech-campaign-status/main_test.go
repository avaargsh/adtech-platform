package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
)

func TestStatusRequiresExplicitViewAndCapability(t *testing.T) {
	for _, args := range [][]string{nil, {"-tenant", "preview"}, {"-view", "desired"}, {"-tenant", "preview", "-view", "serving"}, {"-tenant", "preview", "-view", "desired", "extra"}, {"-tenant", "preview", "-tenant", "other", "-view", "desired"}} {
		var out, errOut bytes.Buffer
		read := func(context.Context, string, string, string) (observation, error) {
			t.Fatal("invalid request reached reader")
			return observation{}, nil
		}
		if code := run(context.Background(), args, "reader", "runtime", &out, &errOut, read); code != 2 || out.Len() != 0 {
			t.Fatalf("args %v: exit %d, output %q", args, code, out.String())
		}
	}
	var out, errOut bytes.Buffer
	if code := run(context.Background(), []string{"-tenant", "preview", "-view", "effective"}, "reader", "", &out, &errOut, nil); code != 2 || out.Len() != 0 {
		t.Fatalf("missing effective capability: exit %d", code)
	}
}

func TestStatusReadsOnlySelectedView(t *testing.T) {
	for _, tc := range []struct{ view, dsn string; found bool }{{"desired", "reader", false}, {"effective", "runtime", true}} {
		var out, errOut bytes.Buffer
		read := func(ctx context.Context, view, tenant, dsn string) (observation, error) {
			if view != tc.view || tenant != "preview" || dsn != tc.dsn {
				t.Fatalf("wrong capability or identity")
			}
			if _, ok := ctx.Deadline(); !ok { t.Fatal("missing deadline") }
			o := observation{Found: tc.found}
			if tc.found { o.Generation = 2; o.SnapshotVersion = "snapshot"; o.RuntimeVersion = "runtime"; o.WorkerIDs = []string{"worker"} }
			return o, nil
		}
		code := run(context.Background(), []string{"-tenant", "preview", "-view", tc.view}, "reader", "runtime", &out, &errOut, read)
		var got map[string]any
		if code != 0 || json.Unmarshal(out.Bytes(), &got) != nil || got["tenant_id"] != "preview" || got["view"] != tc.view || got["found"] != tc.found || got["serving_verified"] != false {
			t.Fatalf("unexpected status: %d %q %q", code, out.String(), errOut.String())
		}
		if !tc.found && (got["generation"] != nil || got["worker_ids"] != nil) { t.Fatal("absent view fabricated evidence") }
		if tc.found && (got["generation"] != float64(2) || got["runtime_version"] != "runtime") { t.Fatal("lost effective identity") }
	}
}

func TestStatusFailureDoesNotDiscloseDriverError(t *testing.T) {
	var out, errOut bytes.Buffer
	read := func(context.Context, string, string, string) (observation, error) {
		return observation{}, errors.New("secret DSN")
	}
	code := run(context.Background(), []string{"-tenant", "preview", "-view", "desired"}, "secret", "", &out, &errOut, read)
	if code != 1 || out.Len() != 0 || strings.Contains(errOut.String(), "secret") {
		t.Fatalf("unexpected failure: %d %q %q", code, out.String(), errOut.String())
	}
}
