// Command openrtb-model-demo exports and runs synthetic calibrated RTB models.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"time"

	"github.com/avaargsh/adtech-platform/algorithms/predict"
	"github.com/avaargsh/adtech-platform/algorithms/simulator"
	"github.com/avaargsh/adtech-platform/internal/adapters/openrtb"
	"github.com/avaargsh/adtech-platform/internal/auction"
	"github.com/avaargsh/adtech-platform/internal/demand"
	"github.com/avaargsh/adtech-platform/internal/openrtbdemo"
)

const sample = `{"id":"auction-1","test":1,"at":1,"imp":[{"id":"imp-1","banner":{"w":300,"h":250},"bidfloor":1}],"tmax":1000}`

func run(ctx context.Context,args []string,artifactInput io.Reader,out io.Writer) error {
	if len(args)==0 {return errors.New("expected export, export-frozen, run, run-frozen, budget-frozen, release-compile or release-verify")}
	switch args[0] {
	case "export", "export-frozen":
		if len(args)!=1 {return errors.New("export takes no arguments")}
		cfg:=simulator.DefaultConfig()
		cfg.ScenarioVersion=simulator.ContextVersion
		cfg.Requests=10000
		cfg.Seed=42
		cfg.BudgetNano=3_000_000_000
		var raw []byte
		if args[0]=="export-frozen" {
			b,err:=predict.FitFrozenRTBBundle(cfg,101,[]uint64{701,702})
			if err!=nil {return err}
			raw,err=predict.EncodeFrozenRTBBundle(b)
			if err!=nil {return err}
		} else {
			a,err:=predict.FitRTBCalibratedArtifact(cfg,101)
			if err!=nil {return err}
			raw,err=predict.EncodeRTBCalibratedArtifact(a)
			if err!=nil {return err}
		}
		if err:=ctx.Err();err!=nil {return err}
		_,err:=out.Write(append(raw,'\n'))
		return err
	case "release-compile", "release-verify":
		return runFrozenRelease(ctx,args[0],args[1:],out)
	case "budget-frozen":
		return runFrozenBudget(ctx,args[1:],artifactInput,out)
	case "run", "run-frozen":
		fs:=flag.NewFlagSet("run",flag.ContinueOnError)
		fs.SetOutput(io.Discard)
		file:=fs.String("artifact","","local canonical artifact path")
		useSample:=fs.Bool("sample",false,"use built-in banner request")
		device:=fs.String("device","mobile","trusted synthetic device")
		fixed:=fs.Int64("fixed-bid-micro-cpm",0,"optional fixed competitor")
		m:=openrtbdemo.ModelQuote{BidID:"model-bid"}
		fs.Int64Var(&m.ConversionValueNano,"conversion-value-nano",100_000_000_000,"synthetic conversion value")
		fs.Int64Var(&m.MaxBidMicroCPM,"max-bid-micro-cpm",2000000,"bid cap")
		fs.Int64Var(&m.RemainingNano,"remaining-nano",2000000,"synthetic budget snapshot")
		fs.Int64Var(&m.ShadingBPS,"shading-bps",10000,"bid shading")
		if err:=fs.Parse(args[1:]);err!=nil {return err}
		if fs.NArg()!=0 || *fixed<0 || *fixed>1_000_000_000_000 {return errors.New("invalid command arguments")}
		m.Device=*device
		limit:=int64(predict.MaxCalibratedArtifactBytes)
		if args[0]=="run-frozen" {limit=predict.MaxFrozenRTBBundleBytes}
		if *file!="" {
			info,err:=os.Stat(*file)
			if err!=nil {return err}
			if !info.Mode().IsRegular() || info.Size()>limit {return errors.New("invalid artifact file")}
			f,err:=os.Open(*file)
			if err!=nil {return err}
			defer f.Close()
			artifactInput=f
		}
		if artifactInput==nil {return errors.New("artifact path is required")}
		raw,err:=io.ReadAll(io.LimitReader(artifactInput,limit+1))
		if err!=nil {return err}
		if args[0]=="run-frozen" {
			b,err:=predict.DecodeFrozenRTBBundle(raw)
			if err!=nil {return err}
			s,err:=predict.NewFrozenRTBScorer(b)
			if err!=nil {return err}
			m.Frozen=&s
		} else {
			m.Artifact,err=predict.DecodeRTBCalibratedArtifact(raw)
			if err!=nil {return err}
		}
		scenarios:=[]openrtbdemo.Scenario{{AdapterID:"model",Seat:"seat-model",Model:&m}}
		if *fixed>0 {scenarios=append(scenarios,openrtbdemo.Scenario{AdapterID:"fixed",Seat:"seat-fixed",Quote:&demand.Quote{BidID:"fixed-bid",Currency:"USD",Price:auction.Price(*fixed)}})}
		f,err:=openrtbdemo.New(openrtbdemo.Config{Currency:"USD",Width:300,Height:250,
			MaxInFlight:1,MaxConcurrentBids:2,RequestCeiling:time.Second,BidTimeout:900*time.Millisecond,Scenarios:scenarios})
		if err!=nil {return err}
		data:=[]byte(sample)
		if !*useSample {
			data,err=io.ReadAll(io.LimitReader(os.Stdin,openrtb.MaxRequestBytes+1))
			if err!=nil {return err}
		}
		e,err:=f.RunWithModelEvidence(ctx,data)
		if err!=nil {return err}
		return json.NewEncoder(out).Encode(e)
	default:
		return errors.New("expected export, export-frozen, run, run-frozen, budget-frozen, release-compile or release-verify")
	}
}

func main(){
	if err:=run(context.Background(),os.Args[1:],nil,os.Stdout);err!=nil {
		fmt.Fprintln(os.Stderr,err)
		os.Exit(1)
	}
}
