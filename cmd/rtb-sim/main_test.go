package main

import (
	"bytes"
	"encoding/json"
	"testing"

	"github.com/avaargsh/adtech-platform/algorithms/simulator"
)

func TestCLIReplayAndFailure(t *testing.T) {
	args := []string{"-seed", "42", "-requests", "12", "-budget-nano", "0"}
	var a, b, stderr bytes.Buffer
	if code := run(args, nil, &a, &stderr); code != 0 {
		t.Fatal(code, stderr.String())
	}
	if code := run(args, nil, &b, &stderr); code != 0 {
		t.Fatal(code, stderr.String())
	}
	if !bytes.Equal(a.Bytes(), b.Bytes()) {
		t.Fatal("CLI replay differs")
	}
	var r simulator.Report
	if err := json.Unmarshal(a.Bytes(), &r); err != nil {
		t.Fatal(err)
	}
	if r.Version != simulator.Version || r.Config.Requests != 12 || r.Config.BudgetNano != 0 || len(r.Results) != 2 {
		t.Fatal("unexpected report")
	}
	for _, result := range r.Results {
		if len(result.Decisions) != 12 || result.Summary.SpendNano != 0 || result.Summary.Wins != 0 {
			t.Fatal("invalid zero-budget report")
		}
	}
	for _, invalid := range [][]string{{"-requests", "0"}, {"-seed", "-1"}, {"junk"}} {
		a.Reset()
		stderr.Reset()
		if code := run(invalid, nil, &a, &stderr); code == 0 || a.Len() != 0 || stderr.Len() == 0 {
			t.Fatalf("invalid CLI input accepted: %v", invalid)
		}
	}
}
