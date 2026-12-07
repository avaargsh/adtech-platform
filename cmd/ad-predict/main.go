// ad-predict runs the default synthetic CPU benchmark and emits JSON.
package main

import (
	"encoding/json"
	"fmt"
	"os"

	"github.com/avaargsh/adtech-platform/algorithms/contextdata"
	"github.com/avaargsh/adtech-platform/algorithms/predict"
)

func main() {
	ds, err := contextdata.Generate(contextdata.DefaultConfig())
	if err == nil {
		var report predict.Report
		report, err = predict.Run(ds)
		if err == nil {
			enc := json.NewEncoder(os.Stdout)
			enc.SetIndent("", "  ")
			err = enc.Encode(report)
		}
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
