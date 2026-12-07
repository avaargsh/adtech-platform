package demo

import (
 "context"
 "database/sql"
 "errors"
 "net/http"

 "github.com/avaargsh/adtech-platform/internal/configsnapshot"
)

type preparedConfirmation struct {
 tenant string
 generation int64
 snapshotVersion,runtimeVersion string
}

// BuildAndAcknowledge builds but does not serve a confirmed runtime and
// records its exact preparation under the authority's generation lock.
// Historical-only preparation cannot ACK. A failed/stale/uncertain ACK
// returns no handler. A successful ACK still is not serving permission;
// the desired generation may advance immediately after commit.
func(p *PreparedPolicyRuntime) BuildAndAcknowledge(ctx context.Context,worker string,acker *configsnapshot.RuntimePreparationAcker,trader,delivery,billing *sql.DB)(http.Handler,error){
 if p==nil||p.confirmed==nil||acker==nil{return nil,errors.New("missing confirmed runtime preparation or ACK authority")}
 h,err:=p.BuildHandler(ctx,trader,delivery,billing)
 if err!=nil{return nil,err}
 c:=p.confirmed
 if err:=acker.Record(ctx,c.tenant,c.generation,worker,c.snapshotVersion,c.runtimeVersion);err!=nil{return nil,err}
 return h,nil
}
