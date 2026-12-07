# AD-CFG-001 — route/policy snapshot compiler

V0.3 groundwork, independent from V0.2 release. The compiler is pure Go,
not wired into the gateway, database, or deployment. A trusted caller
supplies one tenant and 1–32 bidder routes, each including campaign,
contract version, currency, publisher, creative, fee basis points and
authorization TTL. Reject duplicate bidder IDs, inconsistent currencies
for a shared campaign/account, invalid IDs, fee outside 0–10000 and TTL
outside 1–300 seconds. New IDs use a bounded ASCII alphabet; this is not
a migration of existing arbitrary IDs. Currency validation is syntactic.

Sort routes by exact bidder ID; encode the fixed JSON struct with
`format=adtech.route-policy/v1` and hash those bytes using SHA-256.
The resulting version is `sha256:<64 lowercase hex characters>`. The
format marker, tenant and every route/policy field are included in the
digest. Never change the canonical encoding of v1 in place. Snapshot
accessors copy all slices; callers cannot mutate compiled content through
the exported API. Input mutation concurrent with compilation is not
supported.

This is a **partial configuration identity**, not the full durable auction
config version: adapter endpoints, timeouts, auction behavior, credentials,
targeting and inventory are not represented. Do not substitute this digest
for the existing gateway version or publish policies from it yet. Future
publication must bind complete configuration, persist immutable content,
verify the expected digest, atomically stage authoritative delivery policies,
and fence rollout/ACK. A retry must recover its original configuration
rather than silently evaluate under a different one. No mutable control DB
lookup should enter the synchronous auction path.

The compiler does not validate that campaign/publisher/creative records
exist or that a tenant is authorized to use them. Those checks belong to
a later trusted control-plane publication transaction. SHA-256 provides
content identity, not producer authentication or authorization.

## Read/restore boundary

`Restore(expectedTenant, expectedVersion, raw)` accepts only exact v1
canonical bytes, at most 64 KiB. The caller obtains expected tenant and
digest from trusted metadata. Restore parses and recompiles, then requires
byte-for-byte equality and matching digest. A digest computed from an
untrusted payload alone is not an authority. Reject noncanonical whitespace,
field aliases, duplicate/unknown keys, omitted or null zero values, unsorted
routes, trailing documents, unsupported formats and invalid policy bounds
even if the provided digest matches those malformed bytes. Never rewrite
persisted data to make verification pass. The returned snapshot owns its
content; callers must not concurrently mutate raw during restoration.
The fixed v1 golden encoding is covered by tests. This codec is not a
persistent registry, signature scheme or rollout mechanism.
