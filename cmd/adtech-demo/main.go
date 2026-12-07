// adtech-demo runs either a local mock DSP or the local synthetic trading gateway.
package main

import (
	"context"
	"encoding/hex"
	"errors"
	"flag"
	"fmt"
	"log"
	"net"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/avaargsh/adtech-platform/internal/demo"
	_ "github.com/lib/pq"
)

func main() {
	if err := run(); err != nil { log.Fatal(err) }
}
func run() error {
	mode := flag.String("mode", "policy", "gateway, mock-dsp, policy, configure-preview or legacy-policy (test only)")
	listen := flag.String("listen", "", "literal loopback address; default depends on mode")
	endpoint := flag.String("dsp", "http://127.0.0.1:8081/bid", "trusted synthetic DSP endpoint")
	currency := flag.String("currency", "USD", "mock DSP currency")
	price := flag.String("price", "1.234567", "mock DSP decimal CPM")
	admission := flag.Int("admission", 64, "max simultaneous admitted requests")
	fanout := flag.Int("fanout", 16, "max simultaneous demand calls")
	timeout := flag.Duration("timeout", 100*time.Millisecond, "demand timeout")
	flag.Parse()
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	var h http.Handler
	var err error
	switch *mode {
	case "gateway":
		if *listen == "" { *listen = "127.0.0.1:8080" }
		h, err = demo.Trading(*endpoint, *admission, *fanout, *timeout)
	case "configure-preview":
		if err := previewFlags(false); err != nil { return err }
		return configurePreview(ctx)
	case "policy":
		if err := previewFlags(true); err != nil { return err }
		if *listen == "" { *listen = "127.0.0.1:8080" }
		if err := demo.ValidateListen(*listen); err != nil { return err }
		var closePools func()
		h, closePools, err = effectivePreviewRuntime(ctx)
		if closePools != nil { defer closePools() }
	case "legacy-policy":
		if *listen == "" { *listen = "127.0.0.1:8080" }
		if err := demo.ValidateListen(*listen); err != nil { return err }
		var closePools func()
		h, closePools, err = legacyPolicyRuntime(ctx,*endpoint,*currency,*admission,*fanout,*timeout)
		if closePools != nil { defer closePools() }
	case "mock-dsp":
		if *listen == "" { *listen = "127.0.0.1:8081" }
		h, err = demo.MockDSP(*currency, *price)
	default:
		return fmt.Errorf("unknown mode %q", *mode)
	}
	if err != nil { return err }
	if err := demo.ValidateListen(*listen); err != nil { return err }
	l, err := net.Listen("tcp", *listen)
	if err != nil { return err }
	log.Printf("synthetic %s listening on %s; no real advertising or spend", *mode, l.Addr())
	return demo.Serve(ctx, l, h)
}

func legacyPolicyRuntime(ctx context.Context,endpoint,currency string,admission,fanout int,timeout time.Duration)(http.Handler,func(),error){
 secret,err:=hex.DecodeString(os.Getenv("ADTECH_DEMO_HMAC_HEX"))
 if err!=nil{return nil,nil,errors.New("invalid policy demo HMAC secret encoding")}
 c:=demo.PolicyConfig{Endpoint:endpoint,Currency:currency,Admission:admission,Fanout:fanout,DemandTimeout:timeout,DBTimeout:time.Second,
  Tenant:os.Getenv("ADTECH_DEMO_TENANT"),Campaign:os.Getenv("ADTECH_DEMO_CAMPAIGN"),Contract:os.Getenv("ADTECH_DEMO_CONTRACT"),Version:os.Getenv("ADTECH_DEMO_CONFIG"),Creative:os.Getenv("ADTECH_DEMO_CREATIVE"),KeyID:os.Getenv("ADTECH_DEMO_KEY_ID"),Secret:secret}
 pools,closePools,err:=capabilityPools("ADTECH_DEMO_","TRADER","DELIVERY","BILLING")
 if err!=nil{return nil,nil,err}
 h,err:=demo.PolicyTrading(ctx,c,pools["TRADER"],pools["DELIVERY"],pools["BILLING"])
 if err!=nil{closePools();return nil,nil,err}
 return h,closePools,nil
}

// Effective policy settings come from the registered manifest, not old CLI
// flags. Reject overrides rather than silently pretending to apply them.
func previewFlags(listenAllowed bool) error {
	var invalid bool
	flag.Visit(func(f *flag.Flag) {
		if f.Name != "mode" && !(listenAllowed && f.Name == "listen") { invalid = true }
	})
	if invalid || flag.NArg() != 0 { return errors.New("preview settings are manifest-bound; unsupported command override") }
	return nil
}
