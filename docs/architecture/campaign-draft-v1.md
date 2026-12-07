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

## Register a compiled draft

The second command stores the exact compiler envelope in the **existing
immutable configuration snapshot registry**:

```sh
go run ./cmd/adtech-campaign-compile < campaign.json > compiled-campaign.json
ADTECH_CONFIG_WRITER_DSN="$CONFIG_WRITER_DSN" go run ./cmd/adtech-campaign-register < compiled-campaign.json
```

The command uses the existing `configsnapshot.RegistryWriter.Put` path.
The artifact is bounded, duplicate/alias/unknown-key checked, and its embedded
snapshot is restored against the supplied tenant and SHA-256 version before
the write. Exact retries converge on the same immutable (tenant, version,
bytes) identity; the CLI prints its acknowledgement only after the write
returns successfully. If a commit outcome is uncertain, retry the exact same
artifact.

This is an **operator-only trusted capability**, not a tenant-facing API or
tenant authentication/authorization boundary. The envelope's tenant and
version are self-consistency inputs, not authenticated metadata. No source
database DSN or capability is opened by this command. Account/currency
existence is not checked during draft registration: the existing source
`install_policy_projection` transaction checks every account/currency pair
before staging delivery-policy rows.

## Boundaries

- No new table, migration, registry, active pointer or schema authority.
- Registration stores only the immutable partial route-policy snapshot. It
  does not request publication intent, install source policies, project an
  epoch, wait for worker ACK, activate a generation, serve traffic or mutate
  a budget/ledger.
- A registered manifest alone is not permission to serve. The existing
  explicit publication, source projection, worker ACK and activation chain
  remains authoritative.
- Neither authoring command is part of the serving image. Existing product
  binaries, source schema 17, control schema 7 and consumer schema 1 are
  unchanged.
- Tenant ownership, user authentication and business-object authorization
  remain outside this operator CLI and require a separately reviewed
  authenticated control-plane boundary before exposing Campaign authoring
  to tenants.
