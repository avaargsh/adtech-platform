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

## Observe account compatibility before requesting publication

Use a dedicated config reader and the existing independent source
`adtech_budget_auditor` login (not a trader, owner, or mixed budget role).
Point the reader at the configuration database and the auditor at the
corresponding source database. Supply the exact trusted tenant and version
from the registration acknowledgement; the command does not accept a local
draft in place of registered bytes.

```sh
go build -o /tmp/adtech-campaign-preflight ./cmd/adtech-campaign-preflight
ADTECH_CONFIG_READER_DSN="$CONFIG_READER_DSN" \
ADTECH_CAMPAIGN_AUDITOR_DSN="$SOURCE_AUDITOR_DSN" \
  /tmp/adtech-campaign-preflight -tenant preview -version "$SNAPSHOT_VERSION"
```

The report contains the tenant, exact snapshot version, source transaction
observation time, `all_matched`, and at most 32 checks sorted by campaign ID
(one check per distinct campaign, regardless of bidder count). Each check
contains only the campaign, expected currency and one of:

- `MATCHED`: account exists for that tenant and its currency matches.
- `MISSING_ACCOUNT`: no account for that exact tenant and campaign.
- `CURRENCY_MISMATCH`: account exists but currency does not match.

The observed source currency, balances and credentials are not returned.
All checks share a single repeatable-read, read-only source transaction;
lookup errors (including absent/unrestorable registered bytes), identity
failure and query/commit failure return no report. The overall operation is
bounded by 15 seconds. The binary exits 0 for all matched, 3 for a completed
report with at least one mismatch/missing account, 1 for an operational
failure, and 2 for invalid arguments. Use the compiled binary rather than
`go run` if the caller needs the precise process exit status.

The existing auditor role has broader cross-tenant read access; this
command is **not a tenant-facing API**. Its independent-login check rejects
privileged/mixed built-in budget roles, not all possible deployment ACL
drift. Operators must provision the two trusted read capabilities and ensure
the intended source/control database pairing. No new role privileges are
granted.

A matching report is an observation, not permission to publish, install,
activate, trade or bill, and says nothing about available budget (including
zero-limit accounts). There is no cross-database atomic proof; accounts may
change after observation. The source-side installation transaction must
still check exact account and currency under its own locks.

## Request a desired publication

After operator review, use the exact registered tenant/version, a stable
operation ID and the explicit expected desired generation (zero only for
initial publication). The two independent capabilities must belong to the
same trusted configuration database: the existing config reader and
`adtech_config_publisher` login. No source DSN is read by this command.

```sh
ADTECH_CONFIG_READER_DSN="$CONFIG_READER_DSN" \
ADTECH_CONFIG_PUBLISHER_DSN="$CONFIG_PUBLISHER_DSN" \
  go run ./cmd/adtech-campaign-request-publication \
  -tenant preview -version "$SNAPSHOT_VERSION" \
  -operation initial-v1 -expected-generation 0
```

The command resolves exact registered bytes via the existing reader and
delegates immutable operation identity, expected-generation CAS and commit
to `configsnapshot.Publisher.Request`. It does not register a missing
snapshot, infer an expected generation, choose a newer snapshot, consume a
preflight report as authority, or automatically retry a stale publication.
No new database function/role/permission is introduced.

The JSON receipt contains only the tenant, snapshot version, operation ID,
expected generation and requested generation. A successful operation may
be a historical replay: its requested generation is not evidence of the
current desired head, effective runtime, source epoch or permission to
trade. Use the existing desired-read and effective-receipt paths for head
observations. An exact retry after a lost acknowledgement must use the same
tenant, version, operation ID and expected generation. Reusing an operation
ID with different content or introducing a new operation with a stale
fence fails. Review current desired state before choosing a new operation;
do not blindly increment the expected generation.

The binary exits 0 only after recording/acknowledging an intent and writing
the receipt, 1 on an operational failure (including an uncertain commit or
failed receipt write), and 2 for incomplete/invalid arguments. The CLI is
bounded to 15 seconds and sanitizes driver errors; a missing receipt is not
proof of rollback. It is a trusted operator command, not tenant
authorization, and does not prove that the configured DSNs refer to the
same database. It grants no projection/worker/activation/financial
authority. Account compatibility remains rechecked in the existing
source installation transaction when that separate operation is executed.

## Compile the supported synthetic runtime offline

Use the exact compiled Campaign envelope as input and provide all seven
runtime settings explicitly (one single-hyphen flag/value pair per setting):

```sh
go run ./cmd/adtech-campaign-compile-runtime \
  -endpoint http://127.0.0.1:8080/bid \
  -key-id producer -credential-revision rev1 \
  -admission 8 -fanout 2 -demand-timeout 100ms -db-timeout 1s \
  < compiled-campaign.json > compiled-runtime.json
```

This is a read-only authoring command with no database connection or network
operation. It reuses the existing campaign artifact restoration and
`configsnapshot.CompileRuntime` implementation. The output contains
`tenant_id`, `snapshot_version`, `runtime_version` and the exact canonical
`runtime_manifest` object. Keep the source compiled Campaign artifact too.
Do not reserialize the canonical nested object when subsequently restoring it.
Only the existing supported single-mock-route runtime and canonical loopback
HTTP endpoint are accepted. The key ID and credential revision are external
metadata, never a secret or proof of credential possession.

All seven settings are required; duplicate flags, invalid campaign artifacts
or unsupported runtime settings fail without a compiled artifact. The command
does not register or publish configuration, prepare a worker, activate a
generation, bind a predictive model or change funds. Register the canonical runtime artifact only after independent review of the exact
identities, using the existing config reader and runtime writer capabilities:

```sh
ADTECH_CONFIG_READER_DSN="$CONFIG_READER_DSN" \
ADTECH_RUNTIME_WRITER_DSN="$RUNTIME_WRITER_DSN" \
  go run ./cmd/adtech-campaign-register-runtime -tenant preview \
  -snapshot-version "$SNAPSHOT_VERSION" -runtime-version "$RUNTIME_VERSION" \
  < compiled-runtime.json
```

The two DSNs must refer to the same trusted control database. The command
requires the registered snapshot, rejects mismatched or noncanonical runtime
content, and delegates the write to `RuntimeRegistryWriter.Put`. Receipt status
`registered` denotes immutable content storage only; it does not assert current
publication, worker ACK, activation or serving permission. The operation uses a
15-second context, and exact retries recover an uncertain write. No receipt
is proof neither of rollback nor of publication. Never pass secret material in
the artifact. This operator-only tool does not attest database pairing or tenant
authorization.

## Reconcile the registered source projection

The desired generation is separate from the registered complete synthetic
runtime manifest. A trusted operator must first compile and register that
manifest through the existing `configsnapshot.CompileRuntime` /
`RuntimeRegistryWriter.Put` authority (as in the private Compose workflow).
The campaign draft is not a runtime manifest; it does not supply endpoint,
credential revision or runtime limits. This command never synthesizes or
registers a manifest. The existing runtime compiler supports only a single
mock route with explicitly constrained loopback endpoint and runtime fields.
The standalone runtime-manifest registration CLI above stores immutable content only.

Supply the exact tenant, desired generation, desired snapshot version
and registered runtime version, plus independent capabilities:

```sh
ADTECH_CONFIG_READER_DSN="$CONFIG_READER_DSN" \
ADTECH_RUNTIME_READER_DSN="$RUNTIME_READER_DSN" \
ADTECH_PROJECTION_CONTROLLER_DSN="$CONTROLLER_DSN" \
ADTECH_POLICY_INSTALLER_DSN="$INSTALLER_DSN" \
ADTECH_POLICY_VERIFIER_DSN="$VERIFIER_DSN" \
  go run ./cmd/adtech-campaign-reconcile-projection \
  -tenant preview -version "$SNAPSHOT_VERSION" \
  -generation "$DESIRED_GENERATION" -runtime-version "$RUNTIME_VERSION"
```

The first three DSNs must address the same trusted control database (roles
`adtech_config_reader`, `adtech_config_runtime_reader`,
`adtech_config_projection_reconciler`); the last two address the same
trusted source database (roles `adtech_budget_policy_installer` and
`adtech_budget_policy_verifier`). Provision separate least-privilege
logins; the command does not independently attest database pairing or
deployment ACLs. It is not tenant authorization.

The adapter delegates to `ProjectionReconciler.ReconcileRegistered`:
restore exact historical manifest and snapshot, fence the current desired
generation, durably bind the registered target, install the immutable
source rows with account/currency checks, read back the exact installation,
and record fenced control confirmation. Binding, source installation and
confirmation commit separately; there is no distributed transaction.
Missing accounts or denied verification can leave an immutable binding or
staged source rows without confirmation. After a lost response or failed
attempt, inspect the desired identity and retry the same tuple only if
it remains current. A superseded target cannot confirm as current;
staged rows do not constitute evidence of activation. Never substitute a
new target or infer a generation.

Only a successful reconciliation returns a JSON receipt with tenant,
generation, snapshot and runtime version. The receipt acknowledges the
exact identity confirmed by the operation, not the current head at a later
read. The binary exits 0 after confirmation and receipt write, 1 for
operational/uncertain outcomes, 2 for incomplete or invalid arguments.
The operation is bounded to 15 seconds and errors are sanitized. Failure
does not prove rollback of earlier committed stages.

No new source/control schema, writer, publisher, worker preparation ACK,
activation, lease, lease-enforcement opt-in, admission epoch, decision, reservation or ledger path
is introduced. The existing worker, activation and epoch workflow
remains separate.

## Boundaries

- No new table, migration, registry, active pointer or schema authority.
- Registration stores only the immutable partial route-policy snapshot. It
  does not request publication intent, install source policies, project an
  epoch, wait for worker ACK, activate a generation, serve traffic or mutate
  a budget/ledger.
- A registered manifest alone is not permission to serve. The existing
  explicit publication, source projection, worker ACK and activation chain
  remains authoritative.
- None of the five campaign commands is part of the serving image. Existing product
  binaries, source schema 20, control schema 9 and consumer schema 1 are
  unchanged.
- Tenant ownership, user authentication and business-object authorization
  remain outside this operator CLI and require a separately reviewed
  authenticated control-plane boundary before exposing Campaign authoring
  to tenants.
