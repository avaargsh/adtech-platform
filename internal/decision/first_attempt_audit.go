package decision

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"
)

const (
	maxFirstAttemptAuditPage = 200
	firstAttemptAuditTimeout = 2 * time.Second
)

// FirstAttemptAuditState describes only an observed canonical decision
// relationship, not delivery, settlement, DSP completion or permission to
// retry. UNRESOLVED means absence in one source snapshot, not failure.
type FirstAttemptAuditState string

const (
	FirstAttemptUnresolved         FirstAttemptAuditState = "UNRESOLVED"
	FirstAttemptCommittedNoFill    FirstAttemptAuditState = "COMMITTED_NO_FILL"
	FirstAttemptSealedNoDelivery     FirstAttemptAuditState = "SEALED_NO_DELIVERY"
	FirstAttemptCommittedWinner    FirstAttemptAuditState = "COMMITTED_WINNER"
	FirstAttemptIdentityConflict   FirstAttemptAuditState = "IDENTITY_CONFLICT"
	FirstAttemptUnsupportedRuntime FirstAttemptAuditState = "UNSUPPORTED_RUNTIME_IDENTITY"
)

type FirstAttemptAuditKey struct {
	AuctionID string `json:"auction_id"`
	ImpressionID string `json:"impression_id"`
}

type FirstAttemptAuditQuery struct {
	TenantID string
	Limit int
	After *FirstAttemptAuditKey
	State FirstAttemptAuditState // empty includes all states
}

func knownFirstAttemptAuditState(state FirstAttemptAuditState)bool{
	switch state{
	case FirstAttemptUnresolved,FirstAttemptCommittedNoFill,FirstAttemptSealedNoDelivery,FirstAttemptCommittedWinner,FirstAttemptIdentityConflict,FirstAttemptUnsupportedRuntime:return true
	default:return false
	}
}

func (q FirstAttemptAuditQuery) valid() bool {
	return validID(q.TenantID) && q.Limit>=1 && q.Limit<=maxFirstAttemptAuditPage &&
		(q.State==""||knownFirstAttemptAuditState(q.State)) &&
		(q.After==nil || (validID(q.After.AuctionID)&&validID(q.After.ImpressionID)))
}

// FirstAttemptRecoveryDisposition is diagnostic evidence from one source
// snapshot, never an authorization to seal, retry, or release money.
type FirstAttemptRecoveryDisposition string

const (
	RecoveryCurrentEpochHold FirstAttemptRecoveryDisposition = "CURRENT_EPOCH_HOLD"
	RecoveryStaleSealCandidate FirstAttemptRecoveryDisposition = "STALE_SEAL_CANDIDATE"
	RecoveryBlockedReservation FirstAttemptRecoveryDisposition = "BLOCKED_PRIOR_RESERVATION"
	RecoveryCanonicalReplayOnly FirstAttemptRecoveryDisposition = "CANONICAL_REPLAY_ONLY"
	RecoveryTerminalSeal FirstAttemptRecoveryDisposition = "TERMINAL_SEAL"
	RecoveryManualReview FirstAttemptRecoveryDisposition = "MANUAL_REVIEW"
)

type FirstAttemptRecoveryEvidence struct {
	Disposition FirstAttemptRecoveryDisposition `json:"disposition"`
	ClaimedAt *time.Time `json:"claimed_at"` // nil means historical insertion time unknown
	ReservationPresent bool `json:"reservation_present"` // exact key, any state; no amounts
}

func recoveryDisposition(state FirstAttemptAuditState, claim, head int64, reservation bool) FirstAttemptRecoveryDisposition {
	if claim <= 0 || head < claim {
		return RecoveryManualReview
	}
	switch state {
	case FirstAttemptUnresolved:
		if reservation {
			return RecoveryBlockedReservation
		}
		if head > claim {
			return RecoveryStaleSealCandidate
		}
		return RecoveryCurrentEpochHold
	case FirstAttemptCommittedNoFill, FirstAttemptCommittedWinner:
		return RecoveryCanonicalReplayOnly
	case FirstAttemptSealedNoDelivery:
		return RecoveryTerminalSeal
	}
	return RecoveryManualReview
}

type FirstAttemptAuditEntry struct {
	Key FirstAttemptAuditKey `json:"key"`
	State FirstAttemptAuditState `json:"state"`
	ClaimGeneration int64 `json:"claim_generation"`
	SourceGeneration int64 `json:"source_generation"`
	Recovery FirstAttemptRecoveryEvidence `json:"recovery"`
}

type FirstAttemptAuditPage struct {
	TenantID string `json:"tenant_id"`
	ObservedAt time.Time `json:"observed_at"`
	State FirstAttemptAuditState `json:"state_filter,omitempty"`
	Entries []FirstAttemptAuditEntry `json:"entries"`
	Next *FirstAttemptAuditKey `json:"next,omitempty"`
}

// FirstAttemptAuditReader is a read-only operator seam over source schema18.
// Use a dedicated login of the existing auditor group. That group can read
// source tables for all tenants; the tenant filter is not tenant authorization.
// No bidder, bid, price, token/digest, credentials, grant or financial rows
// are returned (only exact-key reservation presence). Claim/source generation numbers are observations,
// not proof that a canonical decision was recorded by a particular generation.
type FirstAttemptAuditReader struct { db *sql.DB }

func NewFirstAttemptAuditReader(db *sql.DB) (*FirstAttemptAuditReader,error) {
	if db==nil{return nil,errors.New("first attempt audit database required")}
	return &FirstAttemptAuditReader{db:db},nil
}

// Check the expected independent login in the same read-only transaction
// as the data. Reject superusers, SET ROLE, unsafe attributes and mixed
// adtech_budget capability membership. This is not a general DB ACL audit.
const auditLogin = `SELECT transaction_timestamp(),
 (current_user=session_user AND r.rolcanlogin AND NOT r.rolsuper
  AND NOT r.rolcreatedb AND NOT r.rolcreaterole AND NOT r.rolreplication AND NOT r.rolbypassrls
  AND pg_has_role(r.oid,'adtech_budget_auditor'::regrole,'USAGE')
  AND NOT EXISTS (
   SELECT 1 FROM pg_roles g WHERE left(g.rolname::text,14)='adtech_budget_' AND g.oid<>r.oid
    AND g.rolname<>'adtech_budget_auditor'
    AND pg_has_role(r.oid,g.oid,'MEMBER')
  ))
 FROM pg_roles r WHERE r.rolname=current_user`

// A claim is immutable and its normalized key joins only the exact canonical
// decision in the same MVCC snapshot. Precedence deliberately distinguishes
// mismatched identity and unsupported historical runtime from absence.
// Output bounded by limit+1; database work is time bounded, not a guarantee
// of index-only access or production scan capacity.
const auditFirstAttempts = `WITH source_epoch AS (
 SELECT max(generation) AS source_generation
 FROM adtech_budget.auction_admission_epoch WHERE tenant_id=$1
), classified AS (
 SELECT c.auction_id,c.impression_id,c.generation AS claim_generation,source_epoch.source_generation,c.claimed_at,
 EXISTS(SELECT 1 FROM adtech_budget.reservation p
  WHERE p.tenant_id=c.tenant_id AND p.auction_id=c.auction_id AND p.impression_id=c.impression_id) AS reservation_present,
 CASE
  WHEN r.tenant_id IS NOT NULL AND (d.tenant_id IS NULL OR d.bidder_id IS NOT NULL OR
    r.claim_generation IS DISTINCT FROM c.generation OR r.closed_generation<=c.generation OR
    r.closed_generation>source_epoch.source_generation OR r.reason IS DISTINCT FROM 'STALE_UNRESOLVED') THEN 'IDENTITY_CONFLICT'
  WHEN e.runtime_version COLLATE "C" !~ '^runtime-sha256:[0-9a-f]{64}$' THEN 'UNSUPPORTED_RUNTIME_IDENTITY'
  WHEN d.tenant_id IS NULL THEN 'UNRESOLVED'
  WHEN d.currency IS DISTINCT FROM c.currency OR d.floor_micro_cpm IS DISTINCT FROM c.floor_micro_cpm THEN 'IDENTITY_CONFLICT'
  WHEN d.config_version COLLATE "C" !~ '^runtime-sha256:[0-9a-f]{64}$' THEN 'UNSUPPORTED_RUNTIME_IDENTITY'
  WHEN d.config_version IS DISTINCT FROM e.runtime_version THEN 'IDENTITY_CONFLICT'
  WHEN r.tenant_id IS NOT NULL THEN 'SEALED_NO_DELIVERY'
  WHEN d.bidder_id IS NULL THEN 'COMMITTED_NO_FILL'
  ELSE 'COMMITTED_WINNER'
 END AS state
 FROM adtech_budget.auction_admission_claim c
 JOIN adtech_budget.auction_admission_epoch e ON e.tenant_id=c.tenant_id AND e.generation=c.generation
 LEFT JOIN adtech_budget.auction_decision d
 ON d.tenant_id=c.tenant_id AND d.auction_id=c.auction_id AND d.impression_id=c.impression_id
 LEFT JOIN adtech_budget.auction_admission_resolution r
 ON r.tenant_id=c.tenant_id AND r.auction_id=c.auction_id AND r.impression_id=c.impression_id
 CROSS JOIN source_epoch
 WHERE c.tenant_id=$1
 AND ($2::text IS NULL OR (c.auction_id COLLATE "C",c.impression_id COLLATE "C")>
                         ($2::text COLLATE "C",$3::text COLLATE "C"))
)
 SELECT auction_id,impression_id,state,claim_generation,source_generation,claimed_at,reservation_present FROM classified
 WHERE ($4::text='' OR state=$4::text)
 ORDER BY auction_id COLLATE "C",impression_id COLLATE "C"
 LIMIT $5`

// List returns one bounded page from an explicitly read-only repeatable-read
// transaction and a database-clock observation time. This broader forensic
// audit exposes immutable insertion time if known, not a timeout or liveness
// judgment. A stale seal candidate must still pass the existing explicit
// resolver's request identity, source-head CAS and reservation checks.
// Use the narrower AdmissionObserver for exact lookup and age-bounded sampling. Follow Next
// with the same tenant/state filter to page by immutable key. Each page is a NEW snapshot: rows
// can appear or resolve between requests; restart sweeps to see earlier keys.
// Report no partial or successful-empty page on database/role/context failure.
// This API has no claim repair, release, re-auction or delivery operation.
func (r *FirstAttemptAuditReader) List(parent context.Context,q FirstAttemptAuditQuery)(FirstAttemptAuditPage,error){
	if r==nil||r.db==nil||!q.valid(){return FirstAttemptAuditPage{},errors.New("invalid first attempt audit query")}
	if err:=parent.Err();err!=nil{return FirstAttemptAuditPage{},err}
	ctx,cancel:=context.WithTimeout(parent,firstAttemptAuditTimeout)
	defer cancel()
	tx,err:=r.db.BeginTx(ctx,&sql.TxOptions{ReadOnly:true,Isolation:sql.LevelRepeatableRead})
	if err!=nil{return FirstAttemptAuditPage{},fmt.Errorf("begin first attempt audit: %w",err)}
	defer tx.Rollback()
	var observed time.Time
	var eligible bool
	if err:=tx.QueryRowContext(ctx,auditLogin).Scan(&observed,&eligible);err!=nil{return FirstAttemptAuditPage{},fmt.Errorf("read audit identity: %w",err)}
	if !eligible{return FirstAttemptAuditPage{},errors.New("independent audit login required")}
	out:=FirstAttemptAuditPage{TenantID:q.TenantID,ObservedAt:observed.UTC(),State:q.State,Entries:make([]FirstAttemptAuditEntry,0,q.Limit+1)}
	var afterAuction,afterImpression any
	if q.After!=nil{afterAuction,afterImpression=q.After.AuctionID,q.After.ImpressionID}
	rows,err:=tx.QueryContext(ctx,auditFirstAttempts,q.TenantID,afterAuction,afterImpression,string(q.State),q.Limit+1)
	if err!=nil{return FirstAttemptAuditPage{},fmt.Errorf("read first attempt audit: %w",err)}
	defer rows.Close()
	for rows.Next(){
		var e FirstAttemptAuditEntry
		var claimedAt sql.NullTime
		if err:=rows.Scan(&e.Key.AuctionID,&e.Key.ImpressionID,&e.State,&e.ClaimGeneration,&e.SourceGeneration,&claimedAt,&e.Recovery.ReservationPresent);err!=nil{return FirstAttemptAuditPage{},fmt.Errorf("scan first attempt audit: %w",err)}
		if !validID(e.Key.AuctionID)||!validID(e.Key.ImpressionID)||e.ClaimGeneration<=0||e.SourceGeneration<e.ClaimGeneration{
			return FirstAttemptAuditPage{},errors.New("invalid first attempt audit row")
		}
		if !knownFirstAttemptAuditState(e.State)||(q.State!=""&&q.State!=e.State){
			return FirstAttemptAuditPage{},errors.New("unexpected first attempt audit state")
		}
		if claimedAt.Valid {
			claimed := claimedAt.Time.UTC()
			e.Recovery.ClaimedAt = &claimed
		}
		e.Recovery.Disposition = recoveryDisposition(e.State,e.ClaimGeneration,e.SourceGeneration,e.Recovery.ReservationPresent)
		out.Entries=append(out.Entries,e)
	}
	if err:=rows.Err();err!=nil{return FirstAttemptAuditPage{},fmt.Errorf("read first attempt audit rows: %w",err)}
	if err:=rows.Close();err!=nil{return FirstAttemptAuditPage{},fmt.Errorf("close first attempt audit rows: %w",err)}
	if len(out.Entries)>q.Limit{
		out.Entries=out.Entries[:q.Limit]
		next:=out.Entries[len(out.Entries)-1].Key
		out.Next=&next
	}
	if err:=ctx.Err();err!=nil{return FirstAttemptAuditPage{},err}
	if err:=tx.Commit();err!=nil{return FirstAttemptAuditPage{},fmt.Errorf("complete first attempt audit: %w",err)}
	if err:=ctx.Err();err!=nil{return FirstAttemptAuditPage{},err}
	return out,nil
}
