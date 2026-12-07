package simulator

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"reflect"
)

const MaxReportBytes = 32 << 20

// DecodeReport accepts the canonical paired simulator report (arbitrary JSON
// whitespace, exact field representation/order). Missing booleans, duplicate
// keys, trailing documents and unknown fields must not be silently defaulted.
func DecodeReport(input io.Reader) (Report, error) {
	raw, err := io.ReadAll(io.LimitReader(input, MaxReportBytes+1))
	if err != nil {
		return Report{}, fmt.Errorf("read report: %w", err)
	}
	if len(raw) > MaxReportBytes {
		return Report{}, fmt.Errorf("source report exceeds %d bytes", MaxReportBytes)
	}
	var report Report
	// Unmarshal avoids the decoder's additional full-object read buffer.
	// The canonical comparison below still rejects unknown fields.
	if err := json.Unmarshal(raw, &report); err != nil {
		return Report{}, fmt.Errorf("decode report: %w", err)
	}
	var compact bytes.Buffer
	if err := json.Compact(&compact, raw); err != nil {
		return Report{}, fmt.Errorf("invalid report JSON: %w", err)
	}
	canonical, err := json.Marshal(report)
	if err != nil {
		return Report{}, err
	}
	if !bytes.Equal(compact.Bytes(), canonical) {
		return Report{}, fmt.Errorf("report must use canonical rtb-sim JSON fields and order")
	}
	return report, nil
}

// BuildDatasetFromReport verifies both policies against a deterministic replay
// before using the same export path as BuildDataset. This establishes synthetic
// replay identity, not authenticity of externally produced ad events.
func BuildDatasetFromReport(report Report, strategy Strategy) (Dataset, error) {
	if err := validateDatasetRequest(report.Config, strategy); err != nil {
		return Dataset{}, err
	}
	if report.Version != Version && report.Version != ContextVersion {
		return Dataset{}, fmt.Errorf("unknown report version %q", report.Version)
	}
	expected, err := Run(report.Config)
	if err != nil {
		return Dataset{}, fmt.Errorf("replay source: %w", err)
	}
	if !reflect.DeepEqual(report, expected) {
		return Dataset{}, fmt.Errorf("source report does not match deterministic replay")
	}
	return datasetFromReplay(expected, strategy)
}
