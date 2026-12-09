// Package openrtbbench measures the isolated, non-billable in-process fixture.
package openrtbbench

import (
	"context"
	"errors"
	"fmt"
	"runtime"
	"sort"
	"sync"
	"time"

	"github.com/avaargsh/adtech-platform/internal/auction"
	"github.com/avaargsh/adtech-platform/internal/demand"
	"github.com/avaargsh/adtech-platform/internal/openrtbdemo"
)

const MaxRequests = 100000

type Config struct {
	Requests     int  `json:"requests"`
	Warmup       int  `json:"warmup"`
	Workers      int  `json:"workers"`
	DSPs         int  `json:"dsps"`
	Admission    int  `json:"admission"`
	Slots        int  `json:"slots"`
	TmaxMS       int  `json:"tmax_ms"`
	BidTimeoutMS int  `json:"bid_timeout_ms"`
	DelayMS      int  `json:"delay_ms"`
	DeadlineMS   int  `json:"deadline_ms"`
	NoBid        bool `json:"no_bid"`
}

type Latency struct {
	P50 int64 `json:"p50_ns"`
	P95 int64 `json:"p95_ns"`
	P99 int64 `json:"p99_ns"`
}

type Outcome struct {
	Count   int      `json:"count"`
	Latency *Latency `json:"latency"`
}

type Report struct {
	Config       Config  `json:"config"`
	NonBillable  bool    `json:"non_billable"`
	Scope        string  `json:"scope"`
	GoVersion    string  `json:"go_version"`
	GOOS         string  `json:"goos"`
	GOARCH       string  `json:"goarch"`
	GOMAXPROCS   int     `json:"gomaxprocs"`
	ElapsedNS    int64   `json:"elapsed_ns"`
	Attempts     int     `json:"attempts"`
	Candidate    Outcome `json:"candidate"`
	NoFill       Outcome `json:"no_fill"`
	Busy         Outcome `json:"busy"`
	ContextError Outcome `json:"context_error"`
	RequestError Outcome `json:"request_error"`
	OtherError   Outcome `json:"other_error"`
	TimedOut     int     `json:"timed_out"`
	OfferedQPS   float64 `json:"offered_qps"`
	AcceptedQPS  float64 `json:"accepted_qps"`
}

type kind int

const (
	candidate kind = iota
	noFill
	busy
	contextError
	requestError
	otherError
	kindCount
)

type sample struct {
	kind     kind
	ns       int64
	timedOut bool
}

func percentiles(ns []int64) *Latency {
	if len(ns) == 0 {
		return nil
	}
	sort.Slice(ns, func(i, j int) bool { return ns[i] < ns[j] })
	rank := func(p int) int64 {
		return ns[(p*len(ns)+99)/100-1]
	}
	return &Latency{P50: rank(50), P95: rank(95), P99: rank(99)}
}

func classify(r openrtbdemo.Result, err error) kind {
	switch {
	case errors.Is(err, openrtbdemo.ErrBusy):
		return busy
	case errors.Is(err, context.Canceled), errors.Is(err, context.DeadlineExceeded):
		return contextError
	case errors.Is(err, openrtbdemo.ErrRequest):
		return requestError
	case err != nil:
		return otherError
	case r.Status == "CANDIDATE":
		return candidate
	case r.Status == "NO_FILL":
		return noFill
	default:
		return otherError
	}
}

func summarize(samples []sample, elapsed time.Duration) Report {
	var groups [kindCount][]int64
	r := Report{Attempts: len(samples), ElapsedNS: elapsed.Nanoseconds()}
	for _, s := range samples {
		groups[s.kind] = append(groups[s.kind], s.ns)
		if s.timedOut && (s.kind == candidate || s.kind == noFill) {
			r.TimedOut++
		}
	}
	out := func(k kind) Outcome {
		return Outcome{Count: len(groups[k]), Latency: percentiles(groups[k])}
	}
	r.Candidate, r.NoFill, r.Busy = out(candidate), out(noFill), out(busy)
	r.ContextError, r.RequestError, r.OtherError = out(contextError), out(requestError), out(otherError)
	r.OfferedQPS = float64(r.Attempts) / elapsed.Seconds()
	r.AcceptedQPS = float64(r.Candidate.Count+r.NoFill.Count) / elapsed.Seconds()
	return r
}

func bounded(n, max int) bool { return n >= 1 && n <= max }

func (c Config) valid() bool {
	return bounded(c.Requests, MaxRequests) && c.Warmup >= 0 && c.Warmup <= 1000 &&
		bounded(c.Workers, 64) && bounded(c.DSPs, 64) && bounded(c.Admission, 64) &&
		bounded(c.Slots, 64) && bounded(c.TmaxMS, 60000) &&
		bounded(c.BidTimeoutMS, c.TmaxMS) && c.DelayMS >= 0 && c.DelayMS <= 60000 &&
		bounded(c.DeadlineMS, 120000)
}

func validate(r openrtbdemo.Result, c Config, id string) error {
	if !r.NonBillable || r.AuctionID != id || r.ImpressionID != "imp-1" || r.Currency != "USD" {
		return errors.New("invalid result identity or scope")
	}
	switch r.Status {
	case "NO_FILL":
		if r.Winner != nil || (!c.NoBid && !r.TimedOut) {
			return errors.New("unexpected no-fill")
		}
	case "CANDIDATE":
		w := r.Winner
		if c.NoBid || w == nil {
			return errors.New("unexpected candidate")
		}
		for i := 0; i < c.DSPs; i++ {
			if w.AdapterID == fmt.Sprintf("dsp-%02d", i) &&
				w.BidID == fmt.Sprintf("bid-%02d", i) &&
				w.PriceMicroCPM == auction.Price(1000000+i) &&
				(r.TimedOut || i == c.DSPs-1) {
				return nil
			}
		}
		return errors.New("unexpected winner identity or price")
	default:
		return errors.New("unknown outcome")
	}
	return nil
}

// phase uses a fixed-size worker pool and a barrier, then records one sample
// per completed invocation. Cancellation of the overall run discards the
// partial report; per-request deadline errors remain measured outcomes.
func phase(ctx context.Context, f *openrtbdemo.Fixture, c Config, prefix string, n int) ([]sample, time.Duration, error) {
	samples := make([]sample, n)
	var ready, done sync.WaitGroup
	start := make(chan struct{})
	errs := make(chan error, c.Workers)
	ready.Add(c.Workers)
	done.Add(c.Workers)
	for w := 0; w < c.Workers; w++ {
		go func(w int) {
			defer done.Done()
			ready.Done()
			<-start
			for i := w; i < n; i += c.Workers {
				if ctx.Err() != nil {
					return
				}
				id := fmt.Sprintf("%s-%06d", prefix, i)
				data := []byte(fmt.Sprintf(`{"id":"%s","test":1,"at":1,"imp":[{"id":"imp-1","banner":{"w":300,"h":250},"bidfloor":1}],"tmax":%d}`, id, c.TmaxMS))
				t := time.Now()
				r, err := f.Run(ctx, data)
				ns := time.Since(t).Nanoseconds()
				k := classify(r, err)
				if err == nil {
					if e := validate(r, c, id); e != nil {
						errs <- e
						return
					}
				}
				samples[i] = sample{kind: k, ns: ns, timedOut: r.TimedOut}
			}
		}(w)
	}
	ready.Wait()
	t := time.Now()
	close(start)
	done.Wait()
	elapsed := time.Since(t)
	if err := ctx.Err(); err != nil {
		return nil, 0, err
	}
	select {
	case err := <-errs:
		return nil, 0, err
	default:
	}
	if elapsed <= 0 {
		return nil, 0, errors.New("invalid measured duration")
	}
	return samples, elapsed, nil
}

func Run(parent context.Context, c Config) (Report, error) {
	if !c.valid() {
		return Report{}, errors.New("invalid benchmark configuration")
	}
	ctx, cancel := context.WithTimeout(parent, time.Duration(c.DeadlineMS)*time.Millisecond)
	defer cancel()
	if err := ctx.Err(); err != nil {
		return Report{}, err
	}
	return runScenarios(ctx, c, fixedScenarios(c))
}

func fixedScenarios(c Config) []openrtbdemo.Scenario {
	scenarios := make([]openrtbdemo.Scenario, c.DSPs)
	for i := range scenarios {
		s := openrtbdemo.Scenario{
			AdapterID: fmt.Sprintf("dsp-%02d", i),
			Seat: fmt.Sprintf("seat-%02d", i),
			Delay: time.Duration(c.DelayMS)*time.Millisecond,
		}
		if !c.NoBid {
			s.Quote = &demand.Quote{BidID: fmt.Sprintf("bid-%02d", i), Currency: "USD", Price: auction.Price(1000000+i)}
		}
		scenarios[i] = s
	}
	return scenarios
}

func runScenarios(ctx context.Context, c Config, scenarios []openrtbdemo.Scenario) (Report, error) {
	if err := ctx.Err(); err != nil {
		return Report{}, err
	}
	f, err := openrtbdemo.New(openrtbdemo.Config{
		Currency: "USD", Width: 300, Height: 250,
		MaxInFlight: c.Admission, MaxConcurrentBids: c.Slots,
		RequestCeiling: time.Duration(c.TmaxMS)*time.Millisecond,
		BidTimeout: time.Duration(c.BidTimeoutMS)*time.Millisecond,
		Scenarios: scenarios,
	})
	if err != nil {
		return Report{}, err
	}
	if c.Warmup > 0 {
		if _, _, err := phase(ctx, f, c, "warmup", c.Warmup); err != nil {
			return Report{}, err
		}
	}
	samples, elapsed, err := phase(ctx, f, c, "measured", c.Requests)
	if err != nil {
		return Report{}, err
	}
	r := summarize(samples, elapsed)
	r.Config, r.NonBillable, r.Scope = c, true, "in_process_synthetic"
	r.GoVersion, r.GOOS, r.GOARCH, r.GOMAXPROCS = runtime.Version(), runtime.GOOS, runtime.GOARCH, runtime.GOMAXPROCS(0)
	return r, nil
}
