# Campaign configuration status (synthetic preview)

Read one existing control-plane observation at a time, using only the
corresponding trusted operator read capability:

```sh
ADTECH_CONFIG_READER_DSN="$CONFIG_READER_DSN" \
  go run ./cmd/adtech-campaign-status -tenant preview -view desired
ADTECH_RUNTIME_READER_DSN="$RUNTIME_READER_DSN" \
  go run ./cmd/adtech-campaign-status -tenant preview -view effective
```

The desired view restores the canonical snapshot via RegistryReader.Desired.
The effective view restores the last committed activation via
RuntimeRegistryReader.EffectiveRuntime, including the activation's recorded
worker set (not current worker liveness). Missing data is `found:false`,
not an error or a fabricated generation zero. Both responses explicitly
report `serving_verified:false`: neither read attests source epoch,
current lease, worker liveness, admission or financial authorization.
Separate calls are not an atomic combined observation. Do not infer
publication, pause, rollback or serving from their comparison alone.

Exit 0 means a completed observation (including absent data), 1 means
operational/output failure, 2 means invalid arguments. Use the compiled
binary for exact exit status. Reads are bounded to 15 seconds. Errors
do not print driver details. This command is operator-only, not tenant
authorization or a public HTTP interface. Do not expose reader DSNs to
the browser. No source DB, writes, new roles, migrations or deployment
changes. Full PG15/16 and Compose acceptance remains required.

## Exact historical runtime lookup

For a canonical private trade, pass the recorded `decision.config_version`
(runtime manifest digest, not the snapshot or contract version):

```sh
ADTECH_RUNTIME_READER_DSN="$RUNTIME_READER_DSN" \\
  go run ./cmd/adtech-campaign-status -tenant preview -view historical \\
    -runtime-version runtime-sha256:<64-lowercase-hex-digits>
```

Replace the placeholder with the exact recorded digest (do not include angle brackets).
Uses only RuntimeRegistryReader.Get and its immutable manifest/snapshot restore.
Found results include runtime_version, snapshot_version and canonical route
metadata (bidder, campaign, contract, currency, publisher, creative, fee, TTL).
Absent results retain requested_runtime_version and found:false, never fall back
to desired/effective or fabricate routes, worker IDs or generation. This is
historical configuration evidence, not proof of activation, serving, spend,
or advertiser ownership. It is a separate operator read, not a cross-DB
atomic snapshot. No manifest bytes, endpoint or credential material are emitted.
