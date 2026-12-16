# Synthetic preview evidence CLI

Run only against the existing trusted disposable Compose preview after rebuilding the image. The tool is read-only, uses the existing preview_auditor capability, and publishes no port.

```sh
docker compose build dsp
docker compose run --rm -T --no-deps evidence budget
docker compose run --rm -T --no-deps evidence trade AUCTION_ID IMPRESSION_ID
```

Use actual auction and impression identifiers from the synthetic trading client. Output is JSON; monetary values are integer nano-currency decimal strings. Trade evidence is an exact-key observation, not a complete history or an authorization; null rows indicate missing evidence. A missing key yields found=false. Budget snapshots are current balances, not before/after histories. Internal reconciliation is not an external payment audit. The auditor has broad source read privileges; this tool is not a public or multi-tenant API. Do not expose its connection string. No mutation commands exist.

PostgreSQL and browser acceptance remain separate gates.
