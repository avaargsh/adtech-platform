package demo

import (
	"context"
	"database/sql"
	"errors"
	"net/http"

	"github.com/avaargsh/adtech-platform/internal/configsnapshot"
	"github.com/avaargsh/adtech-platform/internal/decision"
	"github.com/avaargsh/adtech-platform/internal/demand"
	"github.com/avaargsh/adtech-platform/internal/gateway"
)

// NewSyntheticPolicyAuctionRouter wires the restricted historical lookup and
// replay-only builder before an explicitly supplied first-auction selector.
// Tenant and source database identity are trusted deployment inputs. No
// listener, activation selection, worker authentication, or serving grant
// is established here. Multiple router instances may race on first absence;
// the existing committed decision authority remains canonical.
func NewSyntheticPolicyAuctionRouter(limit int,tenant string,history *decision.HistoricalReader,registry *configsnapshot.RuntimeRegistryReader,trader,delivery *sql.DB,first gateway.FirstAuctionSelector)(http.Handler,error){
	if len(tenant)<1||len(tenant)>128||history==nil||registry==nil||trader==nil||delivery==nil||trader==delivery{
		return nil,errors.New("invalid synthetic router authority")
	}
	for _,c:=range tenant{
		if !(c>='A'&&c<='Z'||c>='a'&&c<='z'||c>='0'&&c<='9'||c=='_'||c=='.'||c==':'||c=='-'){
			return nil,errors.New("invalid synthetic router tenant")
		}
	}
	return gateway.NewHistoricalFirst(limit,func(ctx context.Context,req demand.Request)(http.Handler,bool,error){
		return PrepareHistoricalReplayHandler(ctx,decision.HistoricalRequest{TenantID:tenant,AuctionID:req.AuctionID,ImpressionID:req.ImpressionID,Auction:req.Auction},history,registry,trader,delivery)
	},first)
}
