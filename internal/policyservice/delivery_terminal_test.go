package policyservice

import (
 "context"
 "database/sql"
 "os"
 "testing"
 "time"
)

func TestPostgresDeliveryTerminalState(t *testing.T) {
 dsn, adminDSN := os.Getenv("ADTECH_POLICY_DELIVERY_DSN"), os.Getenv("ADTECH_POLICY_ADMIN_DSN")
 if dsn == "" && adminDSN == "" { t.Skip("explicit integration environment required") }
 if dsn == "" || adminDSN == "" { t.Fatal("both DSNs required") }
 ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
 defer cancel()
 admin, err := sql.Open("postgres", adminDSN)
 if err != nil { t.Fatal(err) }
 defer admin.Close()
 db, err := sql.Open("postgres", dsn)
 if err != nil { t.Fatal(err) }
 defer db.Close()
 d, err := NewDelivery(db)
 if err != nil { t.Fatal(err) }
 for _, q := range []string{
  "INSERT INTO adtech_budget.account(tenant_id,campaign_id,currency,limit_nano) VALUES ('go-policy-terminal','c','USD',1000)",
  "INSERT INTO adtech_budget.delivery_policy(tenant_id,config_version,bidder_id,campaign_id,contract_version,publisher_id,creative_id,fee_bps,ttl_seconds) VALUES ('go-policy-terminal','cfg','dsp','c','v1','pub','creative',1500,300)",
  "SELECT adtech_budget.record_auction_decision('go-policy-terminal','a','i','USD',1,'cfg','dsp','bid','c','v1',101)",
  "SELECT adtech_budget.reserve_candidate('go-policy-terminal','c','a','i','USD',101,'v1','dsp','bid')",
 } {
  if _, err := admin.ExecContext(ctx, q); err != nil { t.Fatal(err) }
 }
 k := Key{TenantID:"go-policy-terminal", AuctionID:"a", ImpressionID:"i"}
 grant, err := d.Authorize(ctx,k)
 if err != nil || !validUUID(grant) { t.Fatalf("grant %q %v",grant,err) }
 replay, err := d.Authorize(ctx,k)
 if err != nil || replay != grant { t.Fatalf("replay %q %v",replay,err) }
 var persisted string
 var grants, bindings, journals, outbox, reserved, consumed int64
 if err := admin.QueryRowContext(ctx, `SELECT
 (SELECT authorization_id::text FROM adtech_budget.delivery_authorization WHERE tenant_id='go-policy-terminal'),
 (SELECT count(*) FROM adtech_budget.delivery_authorization WHERE tenant_id='go-policy-terminal'),
 (SELECT count(*) FROM adtech_budget.delivery_policy_binding WHERE tenant_id='go-policy-terminal'),
 (SELECT count(*) FROM adtech_budget.journal WHERE tenant_id='go-policy-terminal'),
 (SELECT count(*) FROM adtech_budget.billing_outbox WHERE tenant_id='go-policy-terminal'),
 reserved_nano,consumed_nano FROM adtech_budget.account WHERE tenant_id='go-policy-terminal' AND campaign_id='c'`).Scan(&persisted,&grants,&bindings,&journals,&outbox,&reserved,&consumed); err != nil || persisted != grant || grants != 1 || bindings != 1 || journals != 0 || outbox != 0 || reserved != 101 || consumed != 0 { t.Fatalf("authorization changed funds or identity: %q %d %d %d %d %d %d %v",persisted,grants,bindings,journals,outbox,reserved,consumed,err) }
 missing := k
 missing.AuctionID = "missing"
 if got,err := d.Authorize(ctx,missing); err == nil || got != "" { t.Fatalf("missing decision: %q %v",got,err) }
 if _,err := admin.ExecContext(ctx,"SELECT adtech_budget.release('go-policy-terminal','c','a','i')"); err != nil { t.Fatal(err) }
 if got,err := d.Authorize(ctx,k); err == nil || got != "" { t.Fatalf("released grant: %q %v",got,err) }
 if err := admin.QueryRowContext(ctx,"SELECT reserved_nano,consumed_nano FROM adtech_budget.account WHERE tenant_id='go-policy-terminal'").Scan(&reserved,&consumed); err != nil || reserved != 0 || consumed != 0 { t.Fatalf("release balance %d %d %v",reserved,consumed,err) }
 if err := db.Close(); err != nil { t.Fatal(err) }
 if got,err := d.Authorize(ctx,k); err == nil || got != "" { t.Fatalf("closed DB: %q %v",got,err) }
}
