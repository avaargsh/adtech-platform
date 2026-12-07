// adtech-demo runs either a local mock DSP or the local synthetic trading gateway.
package main

import (
	"context"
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
)

func main() {
	if err := run(); err != nil { log.Fatal(err) }
}
func run() error {
	mode := flag.String("mode", "gateway", "gateway or mock-dsp")
	listen := flag.String("listen", "", "literal loopback address; default depends on mode")
	endpoint := flag.String("dsp", "http://127.0.0.1:8081/bid", "trusted synthetic DSP endpoint")
	currency := flag.String("currency", "USD", "mock DSP currency")
	price := flag.String("price", "1.234567", "mock DSP decimal CPM")
	admission := flag.Int("admission", 64, "max simultaneous admitted requests")
	fanout := flag.Int("fanout", 16, "max simultaneous demand calls")
	timeout := flag.Duration("timeout", 100*time.Millisecond, "demand timeout")
	flag.Parse()
	var h http.Handler
	var err error
	switch *mode {
	case "gateway":
		if *listen == "" { *listen = "127.0.0.1:8080" }
		h, err = demo.Trading(*endpoint, *admission, *fanout, *timeout)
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
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	log.Printf("synthetic %s listening on %s; no delivery or billing", *mode, l.Addr())
	return demo.Serve(ctx, l, h)
}
