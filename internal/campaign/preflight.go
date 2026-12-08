package campaign

import (
	"context"
	"database/sql"
	"errors"
	"sort"
	"time"

	"github.com/avaargsh/adtech-platform/internal/configsnapshot"
)

type AccountStatus string

const (
	AccountMatched          AccountStatus = "MATCHED"
	AccountMissing          AccountStatus = "MISSING_ACCOUNT"
	AccountCurrencyMismatch AccountStatus = "CURRENCY_MISMATCH"
)

type AccountCheck struct {
	CampaignID string        `json:"campaign_id"`
	Currency   string        `json:"currency"`
	Status     AccountStatus `json:"status"`
}

type PreflightReport struct {
	TenantID        string         `json:"tenant_id"`
	SnapshotVersion string         `json:"snapshot_version"`
	ObservedAt      time.Time      `json:"observed_at"`
	AllMatched      bool           `json:"all_matched"`
	Accounts        []AccountCheck `json:"accounts"`
}

// The canonical compiler already guarantees one currency per campaign.
// Keep one check per campaign even when multiple bidders share its account.
func requiredAccounts(snapshot *configsnapshot.Snapshot) []AccountCheck {
	accounts := make(map[string]string)
	for _, route := range snapshot.Routes() {
		accounts[route.CampaignID] = route.Currency
	}
	checks := make([]AccountCheck, 0, len(accounts))
	for campaign, currency := range accounts {
		checks = append(checks, AccountCheck{CampaignID: campaign, Currency: currency})
	}
	sort.Slice(checks, func(i, j int) bool { return checks[i].CampaignID < checks[j].CampaignID })
	return checks
}

// Match the existing first-attempt audit capability boundary. An auditor is
// a trusted cross-tenant reader, not a tenant-scoped authorization mechanism.
// This check rejects mixed built-in budget roles, not arbitrary ACL drift.
const preflightAuditLogin = `SELECT transaction_timestamp(),
 (current_user=session_user AND r.rolcanlogin AND NOT r.rolsuper
  AND NOT r.rolcreatedb AND NOT r.rolcreaterole AND NOT r.rolreplication AND NOT r.rolbypassrls
  AND pg_has_role(r.oid,'adtech_budget_auditor'::regrole,'USAGE')
  AND NOT EXISTS (
   SELECT 1 FROM pg_roles g WHERE left(g.rolname::text,14)='adtech_budget_' AND g.oid<>r.oid
    AND g.rolname<>'adtech_budget_auditor'
    AND pg_has_role(r.oid,g.oid,'MEMBER')
  ))
 FROM pg_roles r WHERE r.rolname=current_user`

// Preflight observes account/currency existence for one exact registered
// snapshot. The source query reads only existence and currency equality, not
// balances or an actual mismatched currency. All checks share one MVCC view.
// A match is neither admission nor an assurance of future funds/eligibility:
// install_policy_projection must still perform its authoritative checks.
func Preflight(parent context.Context, reader *configsnapshot.RegistryReader, source *sql.DB, tenant, version string) (PreflightReport, error) {
	if parent == nil || reader == nil || source == nil {
		return PreflightReport{}, errors.New("missing preflight dependency")
	}
	ctx, cancel := context.WithTimeout(parent, 15*time.Second)
	defer cancel()
	snapshot, found, err := reader.Get(ctx, tenant, version)
	if err != nil {
		return PreflightReport{}, errors.New("registered snapshot lookup failed")
	}
	if !found || snapshot == nil {
		return PreflightReport{}, errors.New("registered snapshot not found")
	}
	checks := requiredAccounts(snapshot)
	tx, err := source.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelRepeatableRead, ReadOnly: true})
	if err != nil {
		return PreflightReport{}, errors.New("source observation unavailable")
	}
	defer tx.Rollback()
	var observed time.Time
	var eligible bool
	if err := tx.QueryRowContext(ctx, preflightAuditLogin).Scan(&observed, &eligible); err != nil || !eligible {
		return PreflightReport{}, errors.New("independent source auditor required")
	}

	allMatched := true
	for i := range checks {
		var matches bool
		err := tx.QueryRowContext(ctx, `SELECT currency=$3 FROM adtech_budget.account
			WHERE tenant_id=$1 AND campaign_id=$2`, tenant, checks[i].CampaignID, checks[i].Currency).Scan(&matches)
		switch {
		case errors.Is(err, sql.ErrNoRows):
			checks[i].Status = AccountMissing
		case err != nil:
			return PreflightReport{}, errors.New("source account observation failed")
		case !matches:
			checks[i].Status = AccountCurrencyMismatch
		default:
			checks[i].Status = AccountMatched
		}
		allMatched = allMatched && checks[i].Status == AccountMatched
	}
	if err := tx.Commit(); err != nil {
		return PreflightReport{}, errors.New("source observation did not complete")
	}
	if err := ctx.Err(); err != nil {
		return PreflightReport{}, err
	}
	return PreflightReport{
		TenantID: tenant, SnapshotVersion: version, ObservedAt: observed.UTC(),
		AllMatched: allMatched, Accounts: checks,
	}, nil
}
