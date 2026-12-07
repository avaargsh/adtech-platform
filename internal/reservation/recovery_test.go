package reservation

import (
	"context"
	"database/sql"
	"os"
	"testing"
	"time"

	"github.com/avaargsh/adtech-platform/internal/auction"
)

// This requires the real integration database and its restricted trader login.
func TestPostgresReservationRecovery(t *testing.T) {
	dsn, adminDSN := os.Getenv("ADTECH_PG_TRADER_DSN"), os.Getenv("ADTECH_PG_ADMIN_DSN")
	if dsn == "" && adminDSN == "" {
		t.Skip("explicit PostgreSQL integration environment required")
	}
	if dsn == "" || adminDSN == "" {
		t.Fatal("both DSNs required")
	}
	ctx, stop := context.WithTimeout(context.Background(), 40*time.Second)
	defer stop()
	admin, err := sql.Open("postgres", adminDSN)
	if err != nil { t.Fatal(err) }
	defer admin.Close()
	db, err := sql.Open("postgres", dsn)
	if err != nil { t.Fatal(err) }
	defer db.Close()
	db.SetMaxOpenConns(1)
	s, err := New(db)
	if err != nil { t.Fatal(err) }

	c := Candidate{TenantID: "go-recovery", CampaignID: "c", AuctionID: "a", ImpressionID: "i", ContractVersion: "v1",
		Bid: auction.Bid{BidderID: "dsp", BidID: "bid", Currency: "USD", Price: 100}}
	if _, err := admin.ExecContext(ctx, "INSERT INTO adtech_budget.account(tenant_id,campaign_id,currency,limit_nano) VALUES ('go-recovery','c','USD',100)"); err != nil { t.Fatal(err) }
	holder, err := admin.BeginTx(ctx, nil)
	if err != nil { t.Fatal(err) }
	defer holder.Rollback()
	var holderPID int
	if err := holder.QueryRowContext(ctx, "SELECT pg_backend_pid()").Scan(&holderPID); err != nil { t.Fatal(err) }
	var locked int64
	if err := holder.QueryRowContext(ctx, "SELECT limit_nano FROM adtech_budget.account WHERE tenant_id='go-recovery' AND campaign_id='c' FOR UPDATE").Scan(&locked); err != nil { t.Fatal(err) }

	waitCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	type outcome struct { state State; err error }
	done := make(chan outcome, 1)
	go func() { state, err := s.Reserve(waitCtx, c); done <- outcome{state, err} }()
	deadline := time.NewTimer(10*time.Second)
	defer deadline.Stop()
	ticker := time.NewTicker(25*time.Millisecond)
	defer ticker.Stop()
	var blocked bool
	for !blocked {
		select {
		case got := <-done:
			t.Fatalf("reserve returned before observed lock wait: %+v", got)
		case <-deadline.C:
			t.Fatal("did not observe actual database lock wait")
		case <-ticker.C:
			if err := admin.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM pg_stat_activity WHERE usename='adtech_go_trader' AND wait_event_type='Lock' AND $1=ANY(pg_blocking_pids(pid)))", holderPID).Scan(&blocked); err != nil { t.Fatal(err) }
		}
	}
	cancel()
	select {
	case got := <-done:
		if got.state != Unknown || got.err == nil { t.Fatalf("canceled lock waiter: %+v", got) }
	case <-ctx.Done():
		t.Fatal("canceled waiter did not return")
	}
	if err := holder.Rollback(); err != nil { t.Fatal(err) }

	assertState := func(wantReserved, wantConsumed, wantReservations, wantJournal, wantOutbox int64) {
		t.Helper()
		var r, used, reservations, journal, outbox int64
		err := admin.QueryRowContext(ctx, `SELECT reserved_nano,consumed_nano,
			(SELECT count(*) FROM adtech_budget.reservation WHERE tenant_id='go-recovery'),
			(SELECT count(*) FROM adtech_budget.journal WHERE tenant_id='go-recovery'),
			(SELECT count(*) FROM adtech_budget.billing_outbox WHERE tenant_id='go-recovery')
			FROM adtech_budget.account WHERE tenant_id='go-recovery' AND campaign_id='c'`).Scan(&r,&used,&reservations,&journal,&outbox)
		if err != nil || r != wantReserved || used != wantConsumed || reservations != wantReservations || journal != wantJournal || outbox != wantOutbox {
			t.Fatalf("unexpected persisted state: %d %d %d %d %d (%v)",r,used,reservations,journal,outbox,err)
		}
	}
	assertState(0,0,0,0,0)
	if got, err := s.Reserve(ctx,c); got != Reserved || err != nil { t.Fatalf("exact retry: %q %v",got,err) }
	assertState(100,0,1,0,0)
	var posted string
	if err := admin.QueryRowContext(ctx, "SELECT adtech_budget.accept_billable('go-recovery','c','a','i','e','pub','v1',1000)").Scan(&posted); err != nil || posted != "posted" { t.Fatalf("billing fixture: %q %v",posted,err) }
	if got, err := s.Reserve(ctx,c); got != Consumed || err != nil || got.BudgetReserved() { t.Fatalf("consumed replay: %q %v",got,err) }
	assertState(0,100,1,1,1)
	var violations int
	if err := admin.QueryRowContext(ctx, "SELECT count(*) FROM adtech_budget.reconciliation_violations").Scan(&violations); err != nil || violations != 0 { t.Fatalf("reconciliation violations: %d %v",violations,err) }
}
