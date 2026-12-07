# P1 Campaign draft authoring (v1)

This first Campaign Management increment is an **offline configuration
compiler**, not a new campaign database or a serving/financial authority.
It groups the existing route-policy input by campaign and delegates
validation and canonical serialization to the existing
`configsnapshot.Compile`. The version and canonical bytes are those of
`adtech.route-policy/v1`; there is no new persisted snapshot format.

## Input and output

From the repository root, run:

```sh
go run ./cmd/adtech-campaign-compile < campaign.json
```

Example `campaign.json` (synthetic identifiers only):

```json
{
  "format": "adtech.campaign-draft/v1",
  "tenant_id": "preview",
  "campaigns": [
    {
      "campaign_id": "campaign-a",
      "currency": "USD",
      "routes": [
        {
          "bidder_id": "mock",
          "contract_version": "v1",
          "publisher_id": "publisher-a",
          "creative_id": "creative-a",
          "fee_bps": 1500,
          "ttl_seconds": 60
        }
      ]
    }
  ]
}
```

The command writes one JSON envelope to stdout with `tenant_id`,
`snapshot_version` and `snapshot`. The latter is the original canonical JSON
object, not a new wire format. Preserve the exact snapshot bytes when later
registering through the existing configuration registry (the existing
Restore API rejects reserialized/noncanonical bytes). Inspecting or
compiling an artifact never publishes it or grants authority to serve.

V1 accepts one tenant, 1–32 nonempty unique campaigns, and at most 32 routes
total. Each bidder is unique across all campaigns, as required by the existing
snapshot compiler. Explicit fee (including zero) and TTL are required. Input is
limited to 64 KiB; duplicate, non-lowercase or unknown keys, trailing JSON,
invalid identifiers/currencies/fees/TTLs, and out-of-contract budget fields
fail without a compiled artifact. Campaign and route ordering has no effect
on a valid snapshot's identity. Currency is only syntax-checked.

## Boundaries and next increment

- No mutation of the control registry, source account, journal, or running
  policy. No database connections, environment credentials or network calls.
- A campaign draft cannot allocate money, pause an effective campaign,
  activate a configuration, or authenticate tenant ownership.
- This offline command is not in the serving image. Existing product
  binaries, source schema 17, control schema 7 and consumer schema 1 are
  unchanged.
- A later reviewed increment may register and validate account existence using
  existing trusted capabilities. Publication, source projection, worker ACK,
  activation and epoch installation must still follow the existing explicit
  authority chain; no direct draft-to-serving shortcut.
