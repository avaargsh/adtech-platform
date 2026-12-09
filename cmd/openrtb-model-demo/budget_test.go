package main

import (
	"bytes"
	"context"
	"encoding/json"
	"testing"

	"github.com/avaargsh/adtech-platform/algorithms/predict"
)

func TestFrozenBudgetCommand(t *testing.T) {
	ctx := context.Background()
	var out bytes.Buffer
	if err := run(ctx, []string{"export-frozen"}, nil, &out); err != nil {
		t.Fatal(err)
	}
	raw := append([]byte(nil), out.Bytes()...)
	b, err := predict.DecodeFrozenRTBBundle(raw)
	if err != nil {
		t.Fatal(err)
	}
	out.Reset()
	if err := run(ctx, []string{"budget-frozen"}, bytes.NewReader(raw), &out); err != nil {
		t.Fatal(err)
	}
	var r predict.FrozenBudgetReplay
	if err := json.Unmarshal(out.Bytes(), &r); err != nil {
		t.Fatal(err)
	}
	if r.Version != predict.FrozenBudgetReplayVersion || !r.NonBillable ||
		r.GateSHA256 != b.Gate.SHA256 || r.Decision.Validation.Seed != 703 ||
		r.Decision.Evaluation.Seed != 801 || r.Decision.Dual == nil || r.Decision.Stress != nil {
		t.Fatal("invalid frozen budget command report")
	}
	for _, args := range [][]string{
		{"budget-frozen", "-policy-seed", "101"},
		{"budget-frozen", "-evaluation-seed", "702"},
		{"budget-frozen", "-evaluation-seed", "703"},
		{"budget-frozen", "unexpected"},
	} {
		out.Reset()
		if err := run(ctx, args, bytes.NewReader(raw), &out); err == nil || out.Len() != 0 {
			t.Fatal("invalid budget command accepted", args)
		}
	}
	out.Reset()
	if err := run(ctx, []string{"budget-frozen"}, bytes.NewReader([]byte("{}")), &out); err == nil || out.Len() != 0 {
		t.Fatal("invalid bundle accepted")
	}
}
