// Package demoview projects persisted synthetic evidence without granting trading authority.
package demoview

import (
	"context"
	"database/sql"
	"errors"
	"strconv"
	"time"
)

// Amounts are decimal strings of integer nano-currency units, including in JSON.
type BudgetAccount struct {
	CampaignID    string `json:"campaign_id"`
	Currency      string `json:"currency"`
	LimitNano     string `json:"limit_nano"`
	ReservedNano  string `json:"reserved_nano"`
	ConsumedNano  string `json:"consumed_nano"`
	AvailableNano string `json:"available_nano"`
}

func budgetAccount(id, currency string, limit, reserved, consumed int64) (BudgetAccount, error) {
	if id == "" || len(currency) != 3 || limit < 0 || reserved < 0 || consumed < 0 || consumed > limit || reserved > limit-consumed {
		return BudgetAccount{}, errors.New("invalid persisted budget account")
	}
	for _, c := range currency {
		if c < 'A' || c > 'Z' {
			return BudgetAccount{}, errors.New("invalid currency")
		}
	}
	s := func(n int64) string { return strconv.FormatInt(n, 10) }
	return BudgetAccount{id, currency, s(limit), s(reserved), s(consumed), s(limit - consumed - reserved)}, nil
}

// BudgetSnapshot is a bounded current-state observation, not historical balances,
// external settlement, tenant authorization, or proof of genuine impressions.
type BudgetSnapshot struct {
	Scope                       string          `json:"scope"`
	TenantID                    string          `json:"tenant_id"`
	ObservedAt                  time.Time       `json:"observed_at"`
	Accounts                    []BudgetAccount `json:"accounts"`
	Truncated                   bool            `json:"truncated"`
	HasReconciliationViolations bool            `json:"has_reconciliation_violations"`
}

const accountLimit = 100

// ReadPreviewBudget is for the trusted local operator only. Never expose its DB
// credentials to a browser. The existing auditor has source-wide read access;
// the fixed preview filter is not an authentication boundary.
func ReadPreviewBudget(parent context.Context, db *sql.DB) (BudgetSnapshot, error) {
	if db == nil {
		return BudgetSnapshot{}, errors.New("audit database required")
	}
	ctx, cancel := context.WithTimeout(parent, 2*time.Second)
	defer cancel()
	tx, err := db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true, Isolation: sql.LevelRepeatableRead})
	if err != nil {
		return BudgetSnapshot{}, err
	}
	defer tx.Rollback()
	var observed time.Time
	var eligible bool
	err = tx.QueryRowContext(ctx, `SELECT transaction_timestamp(),
 (current_user=session_user AND current_user='preview_auditor' AND r.rolcanlogin AND NOT r.rolsuper
 AND NOT r.rolcreatedb AND NOT r.rolcreaterole AND NOT r.rolreplication AND NOT r.rolbypassrls
 AND pg_has_role(r.oid,'adtech_budget_auditor'::regrole,'USAGE')
 AND NOT EXISTS (SELECT 1 FROM pg_roles g WHERE left(g.rolname::text,14)='adtech_budget_'
 AND g.oid<>r.oid AND g.rolname<>'adtech_budget_auditor' AND pg_has_role(r.oid,g.oid,'MEMBER')))
 FROM pg_roles r WHERE r.rolname=current_user`).Scan(&observed, &eligible)
	if err != nil {
		return BudgetSnapshot{}, err
	}
	if !eligible {
		return BudgetSnapshot{}, errors.New("independent preview audit login required")
	}
	out := BudgetSnapshot{Scope: "synthetic-preview", TenantID: "preview", ObservedAt: observed.UTC(), Accounts: make([]BudgetAccount, 0)}
	rows, err := tx.QueryContext(ctx, `SELECT campaign_id,currency,limit_nano,reserved_nano,consumed_nano
 FROM adtech_budget.account WHERE tenant_id=$1 ORDER BY campaign_id COLLATE "C" LIMIT $2`, out.TenantID, accountLimit+1)
	if err != nil {
		return BudgetSnapshot{}, err
	}
	defer rows.Close()
	for rows.Next() {
		var id, currency string
		var limit, reserved, consumed int64
		if err := rows.Scan(&id, &currency, &limit, &reserved, &consumed); err != nil {
			return BudgetSnapshot{}, err
		}
		a, err := budgetAccount(id, currency, limit, reserved, consumed)
		if err != nil {
			return BudgetSnapshot{}, err
		}
		out.Accounts = append(out.Accounts, a)
	}
	if err := rows.Err(); err != nil {
		return BudgetSnapshot{}, err
	}
	if err := rows.Close(); err != nil {
		return BudgetSnapshot{}, err
	}
	if len(out.Accounts) > accountLimit {
		out.Accounts = out.Accounts[:accountLimit]
		out.Truncated = true
	}
	err = tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM adtech_budget.reconciliation_violations WHERE tenant_id=$1)`, out.TenantID).Scan(&out.HasReconciliationViolations)
	if err != nil {
		return BudgetSnapshot{}, err
	}
	if err := tx.Commit(); err != nil {
		return BudgetSnapshot{}, err
	}
	if err := ctx.Err(); err != nil {
		return BudgetSnapshot{}, err
	}
	return out, nil
}
