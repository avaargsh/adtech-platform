package main

import (
	"bytes"
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/avaargsh/adtech-platform/internal/openrtbdemo"
)

func TestRunSample(t *testing.T) {
	var out bytes.Buffer
	if err := run(context.Background(), strings.NewReader(sample), &out); err != nil {
		t.Fatal(err)
	}
	var got openrtbdemo.Result
	if err := json.Unmarshal(out.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if got.Status != "CANDIDATE" || !got.NonBillable || got.TimedOut || got.Winner == nil ||
		got.Winner.AdapterID != "dsp-b" || got.Winner.PriceMicroCPM != 2300000 {
		t.Fatalf("unexpected result: %s", out.Bytes())
	}
}

func TestRunInvalid(t *testing.T) {
	for _, input := range []string{`{"test":0}`, strings.Repeat(" ", 16385)} {
		var out bytes.Buffer
		if err := run(context.Background(), strings.NewReader(input), &out); err == nil || out.Len() != 0 {
			t.Fatal("invalid request produced output")
		}
	}
}
