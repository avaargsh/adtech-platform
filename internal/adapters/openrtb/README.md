# Non-billable OpenRTB 2.6 request profile

Upstream: [2.6-202611, exact commit dbfe66c](https://github.com/InteractiveAdvertisingBureau/openrtb2.x/blob/dbfe66cfcaeeb3867b983cbba4def138b5c38622/2.6.md), sections 3.2.1, 3.2.4, 3.2.6, 3.2.10.

This is a pure normalization library for a negotiated offline fixture. It
is **not** general OpenRTB interoperability, an HTTP endpoint, a bid
response, a permission to deliver, or a financial authority. Test-mode
requests must never enter the financial authorization or billing path.

Example with configured currency USD and a caller timeout ceiling:

```json
{"id":"auction-1","test":1,"at":1,"imp":[{"id":"imp-1","banner":{"w":300,"h":250},"bidfloor":1.234567}],"tmax":80}
```

| Object | Allowed fields and local restrictions |
| --- | --- |
| Request | id, imp, test=1, at=1 explicitly, optional cur and tmax |
| Impression | id, banner, optional bidfloor and bidfloorcur; exactly one impression |
| Banner | positive integer w/h or a singleton format with w/h, not both; dimensions at most 10,000 DIPS |
| Currency | configured uppercase three-letter code, optional nonempty unique cur list must contain it; absent cur is pre-negotiated fixture currency |
| Floor | defaults to zero CPM and USD; floor currency must equal configured currency even if floor is zero; no FX |
| Timeout | positive integer milliseconds up to 60,000, clamped to caller ceiling; ceiling must be positive and at most 60 seconds |

IDs are 1–128 printable ASCII bytes without spaces. Prices are parsed by
the existing exact decimal micro-CPM parser; exponents and more than six
decimal places are rejected rather than rounded. Currency syntax is not
an ISO registry membership check. Input is bounded to 16 KiB and nesting
depth 8 (root depth 0), valid UTF-8 only. Null, unknown keys, duplicate
keys, extra JSON values and unsupported constraints are rejected. This
strict allowlist intentionally limits general OpenRTB extensibility;
site, app, device, user, regs, PMP, video, native, audio, and all other
unlisted attributes are unsupported, not silently ignored.

The returned normalized metadata retains dimensions and a relative timeout,
not an enforced deadline. Callers must independently enforce elapsed time.
No production listener or existing runtime integration is provided.

```sh
go test -v ./internal/adapters/openrtb
go test -race ./internal/adapters/openrtb
go test ./internal/adapters/openrtb -run '^$' -fuzz FuzzNormalize -fuzztime 10s
```
