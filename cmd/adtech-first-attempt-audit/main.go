// adtech-first-attempt-audit is a one-shot source audit command. It
// never mutates claims or decisions and must not be used to authorize retry.
package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"

	"github.com/avaargsh/adtech-platform/internal/decision"
	_ "github.com/lib/pq"
)

func run(ctx context.Context,args []string,dsn string,stdout,stderr io.Writer)int{
	fs:=flag.NewFlagSet("adtech-first-attempt-audit",flag.ContinueOnError)
	fs.SetOutput(stderr)
	tenant:=fs.String("tenant","","trusted tenant scope (required)")
	age:=fs.Int64("min-age-seconds",60,"minimum claim age in seconds; not a timeout or retry policy")
	limit:=fs.Int("limit",100,"page size (1-200)")
	state:=fs.String("state","","optional exact claim audit state (e.g. UNRESOLVED)")
	afterAuction:=fs.String("after-auction","","previous page next.auction_id")
	afterImpression:=fs.String("after-impression","","previous page next.impression_id")
	if err:=fs.Parse(args);err!=nil{
		if err==flag.ErrHelp{return 0}
		return 2
	}
	if fs.NArg()!=0||*tenant==""||dsn==""||(*afterAuction=="")!=(*afterImpression==""){
		fmt.Fprintln(stderr,"tenant, audit DSN, and matching continuation fields required")
		return 2
	}
	query:=decision.FirstAttemptAuditQuery{TenantID:*tenant,MinAgeSeconds:*age,Limit:*limit,State:decision.FirstAttemptAuditState(*state)}
	if *afterAuction!=""{query.After=&decision.FirstAttemptAuditKey{AuctionID:*afterAuction,ImpressionID:*afterImpression}}
	db,err:=sql.Open("postgres",dsn)
	if err!=nil{fmt.Fprintln(stderr,"audit database unavailable");return 1}
	defer db.Close()
	db.SetMaxOpenConns(1)
	reader,err:=decision.NewFirstAttemptAuditReader(db)
	if err!=nil{fmt.Fprintln(stderr,"audit unavailable");return 1}
	page,err:=reader.List(ctx,query)
	if err!=nil{
		// Do not print driver errors, DSNs, keys or credentials to stderr.
		fmt.Fprintln(stderr,"audit failed; no report available")
		return 1
	}
	if err:=json.NewEncoder(stdout).Encode(page);err!=nil{fmt.Fprintln(stderr,"write audit report failed");return 1}
	return 0
}

func main(){
	ctx,stop:=signal.NotifyContext(context.Background(),os.Interrupt)
	defer stop()
	os.Exit(run(ctx,os.Args[1:],os.Getenv("ADTECH_FIRST_ATTEMPT_AUDIT_DSN"),os.Stdout,os.Stderr))
}
