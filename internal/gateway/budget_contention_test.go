package gateway

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/avaargsh/adtech-platform/internal/adapters/httpdsp"
	"github.com/avaargsh/adtech-platform/internal/demand"
	"github.com/avaargsh/adtech-platform/internal/reservation"
)

// Two independent HTTP requests compete for one real PostgreSQL budget.
// Observe both blocked database sessions before releasing the fixture lock.
func TestPostgresGatewayBudgetContention(t *testing.T) {
	dsn, adminDSN := os.Getenv("ADTECH_PG_TRADER_DSN"), os.Getenv("ADTECH_PG_ADMIN_DSN")
	if dsn == "" && adminDSN == "" {
		t.Skip("explicit PostgreSQL integration environment required")
	}
	if dsn == "" || adminDSN == "" {
		t.Fatal("both DSNs required")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 25*time.Second)
	defer cancel()
	admin, err := sql.Open("postgres", adminDSN)
	if err != nil { t.Fatal(err) }
	defer admin.Close()
	// The CI DSN is a PostgreSQL URL. Tag all pooled sessions uniquely to
	// distinguish this test from concurrently executing reservation tests.
	u, err := url.Parse(dsn)
	if err != nil || (u.Scheme != "postgres" && u.Scheme != "postgresql") { t.Fatal("expected PostgreSQL URL DSN") }
	q := u.Query()
	q.Set("application_name", "adtech-gateway-budget-contention")
	u.RawQuery = q.Encode()
	db, err := sql.Open("postgres", u.String())
	if err != nil { t.Fatal(err) }
	defer db.Close()
	db.SetMaxOpenConns(2)
	if _, err := admin.ExecContext(ctx, "INSERT INTO adtech_budget.account(tenant_id,campaign_id,currency,limit_nano) VALUES ('gateway-contention','c','USD',1000000)"); err != nil { t.Fatal(err) }
	store, err := reservation.New(db)
	if err != nil { t.Fatal(err) }

	dsp := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var q struct {
			AuctionID string `json:"auction_id"`
			ImpressionID string `json:"impression_id"`
		}
		if err := json.NewDecoder(r.Body).Decode(&q); err != nil {
			http.Error(w,"invalid request",400)
			return
		}
		w.Header().Set("Content-Type","application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"auction_id":q.AuctionID,"impression_id":q.ImpressionID,
			"bid_id":"bid-"+q.AuctionID,"currency":"USD","price":json.Number("1.000000"),
		})
	}))
	defer dsp.Close()
	bidder, err := httpdsp.New(dsp.URL,2*time.Second)
	if err != nil { t.Fatal(err) }
	engine, err := demand.New(2,2*time.Second,[]demand.Adapter{{ID:"trusted",Bidder:bidder}})
	if err != nil { t.Fatal(err) }
	g, err := NewBudgeted(engine,2,store,map[string]Route{
		"trusted":{TenantID:"gateway-contention",CampaignID:"c",ContractVersion:"v1",Currency:"USD"},
	},5*time.Second)
	if err != nil { t.Fatal(err) }
	server := httptest.NewServer(g)
	defer server.Close()

	holder, err := admin.BeginTx(ctx,nil)
	if err != nil { t.Fatal(err) }
	defer holder.Rollback()
	var holderPID int
	if err := holder.QueryRowContext(ctx,"SELECT pg_backend_pid()").Scan(&holderPID); err != nil { t.Fatal(err) }
	var limit int64
	if err := holder.QueryRowContext(ctx,"SELECT limit_nano FROM adtech_budget.account WHERE tenant_id='gateway-contention' AND campaign_id='c' FOR UPDATE").Scan(&limit); err != nil { t.Fatal(err) }

	type response struct { id string; status int; result result; err error }
	responses := make(chan response,2)
	request := func(id string) response {
		out := response{id:id}
		req, err := http.NewRequestWithContext(ctx,http.MethodPost,server.URL+"/v1/auction",strings.NewReader(fmt.Sprintf(`{"auction_id":%q,"impression_id":"i","currency":"USD","floor":0.1}`,id)))
		if err != nil { out.err=err; return out }
		req.Header.Set("Content-Type","application/json")
		resp, err := server.Client().Do(req)
		if err != nil { out.err=err; return out }
		defer resp.Body.Close()
		out.status=resp.StatusCode
		out.err=json.NewDecoder(resp.Body).Decode(&out.result)
		return out
	}
	for _, id := range []string{"a","b"} {
		go func(id string) { responses <- request(id) }(id)
	}
	// One waiter may be queued behind the other; require two live lock waits
	// and at least one direct blocker edge to the fixture transaction.
	deadline := time.NewTimer(3500*time.Millisecond)
	defer deadline.Stop()
	ticker := time.NewTicker(20*time.Millisecond)
	defer ticker.Stop()
	blocked := false
	for !blocked {
		select {
		case got := <-responses:
			t.Fatalf("HTTP request returned before both lock waits were observed: %+v",got)
		case <-deadline.C:
			t.Fatal("did not observe both reservation transactions waiting")
		case <-ticker.C:
			err := admin.QueryRowContext(ctx,`SELECT count(*)=2 AND coalesce(bool_or($1=ANY(pg_blocking_pids(pid))),false)
				FROM pg_stat_activity WHERE application_name='adtech-gateway-budget-contention' AND usename='adtech_go_trader' AND wait_event_type='Lock'
				AND query LIKE 'SELECT adtech_budget.reserve_candidate%'`,holderPID).Scan(&blocked)
			if err != nil { t.Fatal(err) }
		}
	}
	if err := holder.Commit(); err != nil { t.Fatal(err) }
	t.Log("observed two real reservation lock waits before releasing fixture")
	winner, loser := "", ""
	for i:=0;i<2;i++ {
		select {
		case got := <-responses:
			if got.err!=nil || got.status!=200 || got.result.DeliveryAuthorized || got.result.AuctionID!=got.id {
				t.Fatalf("unexpected response: %+v",got)
			}
			switch got.result.Status {
			case "BUDGET_RESERVED":
				if winner!="" || got.result.Price!=1000000 || got.result.BidID!="bid-"+got.id { t.Fatalf("unexpected winner: %+v",got) }
				winner=got.id
			case "NO_FILL":
				if loser!="" || got.result.Price!=0 || got.result.BidID!="" || got.result.BidderID!="" { t.Fatalf("unexpected loser: %+v",got) }
				loser=got.id
			default: t.Fatalf("unexpected status: %+v",got)
			}
		case <-ctx.Done(): t.Fatal("HTTP requests did not finish")
		}
	}
	if winner=="" || loser=="" || winner==loser { t.Fatalf("winner=%q loser=%q",winner,loser) }
	// The synthetic DSP is deterministic here; this is not a general recovery
	// guarantee for HTTP retries that rerun clearing with a changed candidate.
	for _, tc := range []struct{id,status string}{{winner,"BUDGET_RESERVED"},{loser,"NO_FILL"}} {
		got := request(tc.id)
		if got.err!=nil || got.status!=200 || got.result.Status!=tc.status || got.result.DeliveryAuthorized {
			t.Fatalf("stable candidate replay failed: %+v",got)
		}
	}
	var reserved,consumed,reservations,bindings,journals,outbox,violations int64
	var boundAuction,boundBid string
	err=admin.QueryRowContext(ctx,`SELECT reserved_nano,consumed_nano,
		(SELECT count(*) FROM adtech_budget.reservation WHERE tenant_id='gateway-contention'),
		(SELECT count(*) FROM adtech_budget.candidate_binding WHERE tenant_id='gateway-contention'),
		(SELECT count(*) FROM adtech_budget.journal WHERE tenant_id='gateway-contention'),
		(SELECT count(*) FROM adtech_budget.billing_outbox WHERE tenant_id='gateway-contention'),
		(SELECT count(*) FROM adtech_budget.reconciliation_violations)
		FROM adtech_budget.account WHERE tenant_id='gateway-contention' AND campaign_id='c'`).Scan(&reserved,&consumed,&reservations,&bindings,&journals,&outbox,&violations)
	if err!=nil || reserved!=1000000 || consumed!=0 || reservations!=1 || bindings!=1 || journals!=0 || outbox!=0 || violations!=0 {
		t.Fatalf("financial invariant: reserved=%d consumed=%d reservations=%d bindings=%d journals=%d outbox=%d violations=%d err=%v",reserved,consumed,reservations,bindings,journals,outbox,violations,err)
	}
	err=admin.QueryRowContext(ctx,"SELECT auction_id,bid_id FROM adtech_budget.candidate_binding WHERE tenant_id='gateway-contention'").Scan(&boundAuction,&boundBid)
	if err!=nil || boundAuction!=winner || boundBid!="bid-"+winner { t.Fatalf("binding mismatch: %q %q %v",boundAuction,boundBid,err) }
}
