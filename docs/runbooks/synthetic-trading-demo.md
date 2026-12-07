# Synthetic trading demo

This is a loopback-only, unauthenticated development simulator. It is not OpenRTB compliant and does not authorize delivery, reserve budget, or post billing. Health means the HTTP process responds, not that a DSP or database is available.

```sh
go build -o /tmp/adtech-demo ./cmd/adtech-demo
# Terminal 1
/tmp/adtech-demo -mode mock-dsp -price 1.234567
# Terminal 2
/tmp/adtech-demo -mode gateway
# Terminal 3
curl -fsS http://127.0.0.1:8080/healthz
curl -fsS http://127.0.0.1:8080/v1/auction -H 'Content-Type: application/json' -d '{"auction_id":"a","impression_id":"i","currency":"USD","floor":0.1}'
```

Expected result: CANDIDATE, bidder mock, price_micro_cpm 1234567, delivery_authorized false. A floor of 2 produces NO_FILL. Stop both processes with Ctrl-C. The listener is restricted to literal loopback IP addresses; the DSP endpoint is trusted operator configuration, not a user-supplied request value. No production authentication, egress authorization, cross-replica admission or load claim.

Verification: `go test -v ./internal/demo` runs an actual TCP socket round-trip in one test process, plus invalid configuration and loopback checks. `go test -race ./...` and `go vet ./...` are repository CI gates. Manual two-process CLI smoke is a separate gate and is not established by the in-process test.
