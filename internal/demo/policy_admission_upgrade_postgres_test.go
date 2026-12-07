package demo

import (
	"context"
	"database/sql"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/avaargsh/adtech-platform/internal/auction"
	"github.com/avaargsh/adtech-platform/internal/configsnapshot"
	"github.com/avaargsh/adtech-platform/internal/decision"
	"github.com/avaargsh/adtech-platform/internal/demand"
	"github.com/avaargsh/adtech-platform/internal/gateway"
	"github.com/avaargsh/adtech-platform/internal/policyservice"
	"github.com/avaargsh/adtech-platform/internal/reservation"
)

// Run seed against canonical schema17, apply schema18 in place, then verify
// against the same database. Never reconstruct the pre-upgrade rows.
func TestPostgresAdmissionUpgrade(t *testing.T) {
	phase := os.Getenv("ADTECH_ADMISSION_UPGRADE_PHASE")
	if phase == "" {
		t.Skip("explicit disposable schema17 -> 18 upgrade required")
	}
	if phase != "seed" && phase != "verify" {
		t.Fatalf("unknown upgrade phase %q", phase)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	open := func(key string) *sql.DB {
		t.Helper()
		dsn := os.Getenv(key)
		if dsn == "" {
			t.Fatalf("missing %s", key)
		}
		db, err := sql.Open("postgres", dsn)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { db.Close() })
		if err := db.PingContext(ctx); err != nil {
			t.Fatal(err)
		}
		return db
	}
	admin := open("ADTECH_POLICY_INSTALL_ADMIN_DSN")
	trader := open("ADTECH_SOURCE_FENCED_TRADER_DSN")
	projectDB := open("ADTECH_ADMISSION_PROJECTOR_DSN")
	delivery := open("ADTECH_POLICY_DELIVERY_DSN")
	const tenant = "admission-upgrade-go"
	const worker = "worker-a"
	s, d := policyManifestFixture(t, tenant, "http://127.0.0.1:8080/bid")
	m, err := configsnapshot.CompileRuntime(s, d)
	if err != nil {
		t.Fatal(err)
	}
	projector, err := decision.NewEpochProjector(projectDB)
	if err != nil {
		t.Fatal(err)
	}
	advance := func(g int64) {
		t.Helper()
		e := decision.SourceEpoch{Tenant: tenant, Runtime: m.Version(), Snapshot: s.Version(), Canonical: s.Canonical(), Generation: g, Expected: g - 1, OperationID: fmt.Sprintf("upgrade-%d", g), Workers: []string{worker}}
		if err := projector.Project(ctx, e); err != nil {
			t.Fatal(err)
		}
	}
	req := func(id string) decision.Request {
		return decision.Request{TenantID: tenant, AuctionID: id, ImpressionID: "i", ConfigVersion: m.Version(), Auction: auction.Request{Currency: "USD", Floor: 1}}
	}
	store := func(g int64) *decision.FencedStore {
		t.Helper()
		f, err := decision.NewFencedStore(trader, tenant, g, m.Version(), worker)
		if err != nil {
			t.Fatal(err)
		}
		return f
	}
	claim := func(f *decision.FencedStore, id string) *decision.FirstClaim {
		t.Helper()
		c, err := f.Claim(ctx, req(id))
		if err != nil || c == nil {
			t.Fatalf("claim %s: %v", id, err)
		}
		return c
	}
	var calls atomic.Int32
	build := func(g int64) http.Handler {
		t.Helper()
		engine, err := demand.New(2, time.Second, []demand.Adapter{{ID: "mock", Bidder: admissionBidder(func(_ context.Context, r demand.Request) (demand.Quote, bool, error) {
			calls.Add(1)
			return demand.Quote{BidID: "bid-" + r.AuctionID, Currency: "USD", Price: 101}, true, nil
		})}})
		if err != nil {
			t.Fatal(err)
		}
		funds, err := reservation.NewCanonical(trader)
		if err != nil {
			t.Fatal(err)
		}
		auth, err := policyservice.NewDelivery(delivery)
		if err != nil {
			t.Fatal(err)
		}
		h, err := gateway.NewFencedPolicyDelivery(engine, 8, funds, store(g), auth, map[string]gateway.Route{
			"mock": {TenantID: tenant, CampaignID: "campaign", ContractVersion: "contract-v2", Currency: "USD"},
		}, tenant, m.Version(), 2*time.Second)
		if err != nil {
			t.Fatal(err)
		}
		return h
	}
	send := func(h http.Handler, id string, status int, marker string) {
		t.Helper()
		r := httptest.NewRequest(http.MethodPost, "/v1/auction", strings.NewReader(`{"auction_id":"`+id+`","impression_id":"i","currency":"USD","floor":0.000001}`)).WithContext(ctx)
		r.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != status || !strings.Contains(w.Body.String(), marker) {
			t.Fatalf("auction %s: %d %s", id, w.Code, w.Body.String())
		}
	}
	counts := func(wantClaims, wantDecisions int64) {
		t.Helper()
		var claims, decisions, grants, reserved, consumed, journal, drift int64
		err := admin.QueryRowContext(ctx, `SELECT
		 (SELECT count(*) FROM adtech_budget.auction_admission_claim WHERE tenant_id=$1),
		 (SELECT count(*) FROM adtech_budget.auction_decision WHERE tenant_id=$1),
		 (SELECT count(*) FROM adtech_budget.delivery_authorization WHERE tenant_id=$1),
		 reserved_nano,consumed_nano,
		 (SELECT count(*) FROM adtech_budget.journal WHERE tenant_id=$1),
		 (SELECT count(*) FROM adtech_budget.reconciliation_violations)
		 FROM adtech_budget.account WHERE tenant_id=$1 AND campaign_id='campaign'`, tenant).Scan(&claims, &decisions, &grants, &reserved, &consumed, &journal, &drift)
		if err != nil || claims != wantClaims || decisions != wantDecisions || grants != 1 || reserved != 101 || consumed != 0 || journal != 0 || drift != 0 {
			t.Fatalf("claims=%d decisions=%d grants=%d reserved=%d consumed=%d journal=%d drift=%d %v", claims, decisions, grants, reserved, consumed, journal, drift, err)
		}
	}
	var hasTime bool
	if err := admin.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM information_schema.columns WHERE table_schema='adtech_budget' AND table_name='auction_admission_claim' AND column_name='claimed_at')`).Scan(&hasTime); err != nil {
		t.Fatal(err)
	}
	if phase == "seed" {
		if hasTime {
			t.Fatal("seed must run on canonical schema17 without insertion timestamp")
		}
		if _, err := admin.ExecContext(ctx, "INSERT INTO adtech_budget.account(tenant_id,campaign_id,currency,limit_nano) VALUES($1,'campaign','USD',1000)", tenant); err != nil {
			t.Fatal(err)
		}
		installer := open("ADTECH_POLICY_INSTALLER_DSN")
		var installed int
		if err := installer.QueryRowContext(ctx, "SELECT adtech_budget.install_policy_projection($1,$2,$3,$4)", tenant, m.Version(), s.Version(), s.Canonical()).Scan(&installed); err != nil || installed != 1 {
			t.Fatalf("install %d %v", installed, err)
		}
		advance(1)
		first := store(1)
		claim(first, "old-stale")
		if got, err := first.Commit(ctx, claim(first, "old-no-fill"), nil); err != nil || got.Winner != nil {
			t.Fatalf("no-fill %v %v", got, err)
		}
		send(build(1), "old-winner", 200, "DELIVERY_AUTHORIZED")
		advance(2)
		claim(store(2), "old-current")
		counts(4, 2)
		if calls.Load() != 1 {
			t.Fatal("expected exactly one seed demand call")
		}
		t.Log("PASS: canonical schema17 persisted current, stale, committed no-fill and winner")
		return
	}
	if !hasTime {
		t.Fatal("schema18 required")
	}
	counts(4, 2)
	observer, err := decision.NewAdmissionObserver(ctx, open("ADTECH_ADMISSION_OBSERVER_DSN"), tenant)
	if err != nil {
		t.Fatal(err)
	}
	resolver, err := decision.NewClaimResolver(open("ADTECH_CLAIM_RESOLVER_DSN"))
	if err != nil {
		t.Fatal(err)
	}
	observe := func(id string, state decision.AdmissionState, head, claimGen, closed int64, known bool) decision.AdmissionObservation {
		t.Helper()
		o, err := observer.Lookup(ctx, id, "i", req(id).Auction)
		if err != nil || o.State != state || o.SourceGeneration != head || o.ClaimGeneration != claimGen || o.ClosedGeneration != closed || o.ClaimedAt.IsZero() == known || o.ClaimRuntime != m.Version() {
			t.Fatalf("lookup %s: %+v %v", id, o, err)
		}
		return o
	}
	observe("old-current", decision.AdmissionUnresolvedCurrent, 2, 2, 0, false)
	observe("old-stale", decision.AdmissionUnresolvedStale, 2, 1, 0, false)
	observe("old-no-fill", decision.AdmissionCommittedNoFill, 2, 1, 0, false)
	observe("old-winner", decision.AdmissionCommittedWinner, 2, 1, 0, false)
	cutoff := func() time.Time {
		t.Helper()
		var now time.Time
		if err := admin.QueryRowContext(ctx, "SELECT clock_timestamp()").Scan(&now); err != nil {
			t.Fatal(err)
		}
		return now
	}
	list := func(want string) {
		t.Helper()
		rows, err := observer.OldestUnresolved(ctx, cutoff(), 100)
		if err != nil || (want == "" && len(rows) != 0) || (want != "" && (len(rows) != 1 || rows[0].AuctionID != want || rows[0].Observation.ClaimedAt.IsZero())) {
			t.Fatalf("age-bounded backlog %+v %v want %q", rows, err, want)
		}
	}
	list("") // unknown age is not absence, and cannot be ranked by age
	before := cutoff()
	claim(store(2), "new-current")
	newClaim := observe("new-current", decision.AdmissionUnresolvedCurrent, 2, 2, 0, true)
	if newClaim.ClaimedAt.Before(before) || newClaim.ClaimedAt.After(cutoff()) {
		t.Fatal("new insertion timestamp is not from the source clock")
	}
	list("new-current")
	seal := decision.StaleClaimResolution{Request: req("old-stale"), ClaimGeneration: 1, ExpectedSourceGeneration: 2, OperationID: "seal-legacy"}
	if got, err := resolver.Resolve(ctx, seal); err != nil || got != decision.SealedNoDelivery {
		t.Fatalf("historical stale resolution %q %v", got, err)
	}
	observe("old-stale", decision.AdmissionSealedNoDelivery, 2, 1, 2, false)
	for _, id := range []string{"old-winner", "old-no-fill"} {
		in := seal
		in.Request, in.OperationID = req(id), "preserve-"+id
		if got, err := resolver.Resolve(ctx, in); err != nil || got != decision.AlreadyCommitted {
			t.Fatalf("preserve %s %q %v", id, got, err)
		}
	}
	advance(3)
	if got, err := resolver.Resolve(ctx, seal); err != nil || got != decision.SealedNoDelivery {
		t.Fatalf("lost ACK replay after later source epoch %q %v", got, err)
	}
	observe("old-stale", decision.AdmissionSealedNoDelivery, 3, 1, 2, false)
	observe("old-current", decision.AdmissionUnresolvedStale, 3, 2, 0, false)
	if got := observe("new-current", decision.AdmissionUnresolvedStale, 3, 2, 0, true); !got.ClaimedAt.Equal(newClaim.ClaimedAt) {
		t.Fatal("new insertion timestamp changed")
	}
	list("new-current")
	h := build(3)
	send(h, "old-stale", 200, "NO_FILL")
	send(h, "old-no-fill", 200, "NO_FILL")
	send(h, "old-winner", 200, "DELIVERY_AUTHORIZED")
	send(h, "old-current", 503, "")
	send(h, "new-current", 503, "")
	if calls.Load() != 0 {
		t.Fatalf("upgrade replay reached demand %d times", calls.Load())
	}
	counts(5, 3)
	var receipts, unknown int
	if err := admin.QueryRowContext(ctx, `SELECT
	 (SELECT count(*) FROM adtech_budget.auction_admission_resolution WHERE tenant_id=$1),
	 (SELECT count(*) FROM adtech_budget.auction_admission_claim WHERE tenant_id=$1 AND claimed_at IS NULL)`, tenant).Scan(&receipts, &unknown); err != nil || receipts != 1 || unknown != 4 {
		t.Fatalf("receipts=%d legacy unknown times=%d %v", receipts, unknown, err)
	}
	t.Log("PASS: historical times remain unknown, new claims timestamped, exact seal/replay, preserved no-fill/winner, zero new demand or financial drift")
}
