package predict

import (
	"fmt"

	"github.com/avaargsh/adtech-platform/algorithms/simulator"
)

const RTBVersion = "rtb-lr/v1"
const RTBFeatureSchema = "rtb-context-and-floor/v1"

// RTBReport is an offline held-out evaluation, not a legacy contextdata model
// artifact or a deployment grant. Its weights have a distinct feature schema.
// Evaluation covers observed impressions only, conditioned on one behavior
// policy; it does not estimate performance on unobserved or counterfactual traffic.
type RTBReport struct {
	Version         string                   `json:"version"`
	FeatureSchema   string                   `json:"feature_schema"`
	DatasetVersion  string                   `json:"dataset_version"`
	SourceVersion   string                   `json:"source_version"`
	SourceSHA256    string                   `json:"source_sha256"`
	ScenarioSHA256  string                   `json:"scenario_sha256"`
	Config          simulator.Config         `json:"config"`
	Strategy        simulator.Strategy       `json:"strategy"`
	Splits          []simulator.DatasetSplit `json:"splits"`
	CTR             TaskReport               `json:"ctr"`
	CVR             TaskReport               `json:"conditional_cvr"`
	JointConversion []Evaluation             `json:"joint_conversion"`
}

// RunRTB accepts only replay-verified v2 simulator reports. No oracle
// probabilities or market bids enter the predictor, and the source is not
// interpreted as authenticated production traffic.
func RunRTB(source simulator.Report, strategy simulator.Strategy) (RTBReport, error) {
	if source.Version != simulator.ContextVersion {
		return RTBReport{}, fmt.Errorf("RTB LR requires %s", simulator.ContextVersion)
	}
	ds, err := simulator.BuildDatasetFromReport(source, strategy)
	if err != nil {
		return RTBReport{}, err
	}
	return runRTBDataset(ds)
}

// Feature order is intercept, mobile, native, video, floor CPM (micro-CPM
// divided by one million). Desktop and banner are reference categories.
// IDs, split membership, spending, competitor bids and oracle rates are excluded.
func rtbFeatures(row simulator.DatasetRow) ([5]float64, error) {
	x := [5]float64{1, 0, 0, 0, float64(row.FloorMicroCPM) / 1_000_000}
	if row.Context == nil || row.FloorMicroCPM < 0 || int64(row.FloorMicroCPM) > simulator.MaxConversionValueNano {
		return x, fmt.Errorf("invalid RTB feature context")
	}
	switch row.Context.Device {
	case "desktop":
	case "mobile":
		x[1] = 1
	default:
		return x, fmt.Errorf("unknown RTB device")
	}
	switch row.Context.Placement {
	case "banner":
	case "native":
		x[2] = 1
	case "video":
		x[3] = 1
	default:
		return x, fmt.Errorf("unknown RTB placement")
	}
	return x, nil
}

func rtbExamples(rows []simulator.DatasetRow) (ctr, cvr, joint []example, err error) {
	for _, row := range rows {
		x, e := rtbFeatures(row)
		if e != nil {
			return nil, nil, nil, e
		}
		if row.Click == nil {
			if row.ConversionGivenClick != nil || row.ConversionGivenImpression != nil {
				return nil, nil, nil, fmt.Errorf("unobserved impression has conversion labels")
			}
			continue
		}
		if row.ConversionGivenImpression == nil ||
			*row.Click != (row.ConversionGivenClick != nil) ||
			(!*row.Click && *row.ConversionGivenImpression) ||
			(*row.Click && *row.ConversionGivenClick != *row.ConversionGivenImpression) {
			return nil, nil, nil, fmt.Errorf("invalid RTB label chain")
		}
		ctr = append(ctr, example{x, *row.Click})
		joint = append(joint, example{x, *row.ConversionGivenImpression})
		if *row.Click {
			cvr = append(cvr, example{x, *row.ConversionGivenClick})
		}
	}
	return ctr, cvr, joint, nil
}

// Only called on canonical replay output. Splits follow request order,
// not independent seeds or event time. Fit uses train only.
func runRTBDataset(ds simulator.Dataset) (RTBReport, error) {
	var rows [3][]simulator.DatasetRow
	for _, row := range ds.Rows {
		switch row.Split {
		case "train":
			rows[0] = append(rows[0], row)
		case "validation":
			rows[1] = append(rows[1], row)
		case "test":
			rows[2] = append(rows[2], row)
		default:
			return RTBReport{}, fmt.Errorf("unknown RTB split")
		}
	}
	out := RTBReport{Version: RTBVersion, FeatureSchema: RTBFeatureSchema,
		DatasetVersion: ds.Version, SourceVersion: ds.SourceVersion, SourceSHA256: ds.SourceSHA256,
		ScenarioSHA256: ds.ScenarioSHA256, Config: ds.Config, Strategy: ds.Strategy, Splits: ds.Splits}
	for i, name := range []string{"train", "validation", "test"} {
		ctr, cvr, joint, err := rtbExamples(rows[i])
		if err != nil {
			return RTBReport{}, fmt.Errorf("%s: %w", name, err)
		}
		for _, task := range []struct {
			name   string
			es     []example
			report *TaskReport
		}{{"CTR", ctr, &out.CTR}, {"conditional CVR", cvr, &out.CVR}} {
			if i == 0 {
				task.report.Model, err = fitExamples(task.es)
			} else {
				var e Evaluation
				e, err = evaluateExamples(task.report.Model, name, task.es)
				if err == nil {
					task.report.Evaluations = append(task.report.Evaluations, e)
				}
			}
			if err != nil {
				return RTBReport{}, fmt.Errorf("%s %s: %w", name, task.name, err)
			}
		}
		if i > 0 {
			e, err := evaluateJointExamples(out.CTR.Model, out.CVR.Model, name, joint)
			if err != nil {
				return RTBReport{}, fmt.Errorf("%s joint conversion: %w", name, err)
			}
			out.JointConversion = append(out.JointConversion, e)
		}
	}
	return out, nil
}
