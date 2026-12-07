package configsnapshot

import (
 "context"
 "database/sql"
 "errors"
 "strings"
)

// ProjectionEvidence is a historical assertion of verified source policy
// installation, bound to an observed desired generation. It is not active
// configuration or authorization. A newer intent may supersede it.
type ProjectionEvidence struct {
 Generation int64
 SnapshotVersion string
 RuntimeVersion string
 RouteCount int
}

type ProjectionEvidenceRecorder struct {
 db *sql.DB
 verifier *PolicyVerifier
}

func NewProjectionEvidenceRecorder(db *sql.DB, verifier *PolicyVerifier)(*ProjectionEvidenceRecorder,error){
 if db==nil||verifier==nil||verifier.db==nil{return nil,errors.New("missing projection evidence database or verifier")}
 return &ProjectionEvidenceRecorder{db:db,verifier:verifier},nil
}

// VerifyAndRecord reads committed source evidence using a distinct verifier
// connection before taking the control-plane generation fence. Both source
// identity and control DB identity are trusted deployment configuration.
// No distributed transaction, full runtime identity proof or runtime ACK
// is implied. Retry an uncertain result with the same exact inputs; if the
// generation has advanced, even an exact retry must fail as stale.
func(r *ProjectionEvidenceRecorder) VerifyAndRecord(ctx context.Context,generation int64,runtimeVersion string,s *Snapshot)error{
 if generation<=0{return errors.New("invalid projection evidence generation")}
 verified,err:=verifyProjectionInput(runtimeVersion,s)
 if err!=nil{return err}
 count,err:=r.verifier.Verify(ctx,runtimeVersion,verified)
 if err!=nil{return err}
 tx,err:=r.db.BeginTx(ctx,&sql.TxOptions{Isolation:sql.LevelReadCommitted})
 if err!=nil{return err};defer tx.Rollback()
 var stored int
 if err:=tx.QueryRowContext(ctx,"SELECT adtech_config.record_verified_projection($1,$2,$3,$4,$5)",verified.TenantID(),generation,verified.Version(),runtimeVersion,count).Scan(&stored);err!=nil{return err}
 if stored!=count{return errors.New("unexpected projection evidence count")}
 if err:=tx.Commit();err!=nil{return err}
 return ctx.Err()
}

// CurrentVerifiedProjection returns evidence for the desired generation as
// observed in one read-only MVCC snapshot. It restores the exact referenced
// partial snapshot and checks the count; it does not reverify the source.
// Absence is distinct from a failed lookup, and neither permits activation.
func(r *RegistryReader) CurrentVerifiedProjection(ctx context.Context,tenant string)(ProjectionEvidence,bool,error){
 if !validID(tenant){return ProjectionEvidence{},false,errors.New("invalid projection evidence tenant")}
 tx,err:=r.db.BeginTx(ctx,&sql.TxOptions{Isolation:sql.LevelRepeatableRead,ReadOnly:true})
 if err!=nil{return ProjectionEvidence{},false,err};defer tx.Rollback()
 var e ProjectionEvidence
 err=tx.QueryRowContext(ctx,"SELECT generation,snapshot_version,runtime_version,route_count FROM adtech_config.read_current_verified_projection($1)",tenant).Scan(&e.Generation,&e.SnapshotVersion,&e.RuntimeVersion,&e.RouteCount)
 if err==sql.ErrNoRows{
  if err:=tx.Commit();err!=nil{return ProjectionEvidence{},false,err}
  if err:=ctx.Err();err!=nil{return ProjectionEvidence{},false,err}
  return ProjectionEvidence{},false,nil
 }
 if err!=nil{return ProjectionEvidence{},false,err}
 if e.Generation<=0||!validVersion(e.SnapshotVersion)||!strings.HasPrefix(e.RuntimeVersion,"runtime-")||!validVersion(strings.TrimPrefix(e.RuntimeVersion,"runtime-")){
  return ProjectionEvidence{},false,errors.New("invalid projection evidence identity")
 }
 var raw []byte
 if err:=tx.QueryRowContext(ctx,"SELECT adtech_config.read_snapshot($1,$2)",tenant,e.SnapshotVersion).Scan(&raw);err!=nil{return ProjectionEvidence{},false,err}
 s,err:=Restore(tenant,e.SnapshotVersion,raw)
 if err!=nil{return ProjectionEvidence{},false,err}
 if e.RouteCount!=len(s.Routes()){return ProjectionEvidence{},false,errors.New("projection evidence count mismatch")}
 if err:=tx.Commit();err!=nil{return ProjectionEvidence{},false,err}
 if err:=ctx.Err();err!=nil{return ProjectionEvidence{},false,err}
 return e,true,nil
}
