package demo

import (
 "context"
 "database/sql"
 "errors"
 "net"
 "net/http"
 "net/url"
 "strings"
 "time"

 "github.com/avaargsh/adtech-platform/internal/adapters/httpdsp"
 "github.com/avaargsh/adtech-platform/internal/decision"
 "github.com/avaargsh/adtech-platform/internal/demand"
 "github.com/avaargsh/adtech-platform/internal/gateway"
 "github.com/avaargsh/adtech-platform/internal/impression"
 "github.com/avaargsh/adtech-platform/internal/observe"
 "github.com/avaargsh/adtech-platform/internal/policyservice"
 "github.com/avaargsh/adtech-platform/internal/reservation"
)

// PolicyConfig is trusted synthetic deployment configuration, not tenant
// authentication. This runtime must never be exposed outside loopback.
type PolicyConfig struct {
 Endpoint,Tenant,Campaign,Contract,Version,Currency,Creative,KeyID string
 Secret []byte
 Admission,Fanout int
 DemandTimeout,DBTimeout time.Duration
}
func(c PolicyConfig)validate()error{
 u,err:=url.Parse(c.Endpoint)
 if err!=nil||u.Scheme!="http"||u.User!=nil||u.Path!="/bid"||u.RawPath!=""||u.RawQuery!=""||u.ForceQuery||u.Fragment!=""||u.Port()==""{return errors.New("policy demo requires a literal loopback HTTP DSP /bid endpoint")}
 if ip:=net.ParseIP(u.Hostname());ip==nil||!ip.IsLoopback(){return errors.New("policy demo requires loopback DSP")}
 for _,v:=range []string{c.Tenant,c.Campaign,c.Contract,c.Version,c.Currency,c.Creative,c.KeyID}{
  if len(v)==0||len(v)>128||strings.TrimSpace(v)!=v||strings.ContainsRune(v,0){return errors.New("invalid policy demo identity")}
 }
 if len(c.Secret)<32||len(c.Secret)>128||c.Admission<1||c.Admission>gateway.MaxInFlight||c.Fanout<1||c.Fanout>demand.MaxAdapters||
    c.DemandTimeout<=0||c.DemandTimeout>time.Second||c.DBTimeout<=0||c.DBTimeout>2*time.Second{return errors.New("invalid policy demo bounds")}
 return nil
}
func policyMux(auction,billing http.Handler)http.Handler{
 // Avoid ServeMux path-cleaning redirects for signed requests.
 return http.HandlerFunc(func(w http.ResponseWriter,r *http.Request){
  switch r.URL.Path{
  case "/healthz":health(w,r)
  case "/v1/auction":auction.ServeHTTP(w,r)
  case "/v1/impressions":billing.ServeHTTP(w,r)
  default:http.NotFound(w,r)
  }
 })
}

// PolicyTrading takes ownership of no pools; caller closes them after Serve.
// Ping is a startup connectivity check, not a complete schema/role audit.
func PolicyTrading(ctx context.Context,c PolicyConfig,trader,delivery,billing *sql.DB)(http.Handler,error){
 if err:=c.validate();err!=nil{return nil,err}
 if trader==nil||delivery==nil||billing==nil||trader==delivery||trader==billing||delivery==billing{return nil,errors.New("three independent database pools required")}
 for _,db:=range []*sql.DB{trader,delivery,billing}{
  ping,cancel:=context.WithTimeout(ctx,c.DBTimeout)
  err:=db.PingContext(ping);cancel()
  if err!=nil{return nil,errors.New("policy database connectivity unavailable")}
 }
 dsp,err:=httpdsp.New(c.Endpoint,c.DemandTimeout);if err!=nil{return nil,err}
 engine,err:=demand.New(c.Fanout,c.DemandTimeout,[]demand.Adapter{{ID:"mock",Bidder:dsp}});if err!=nil{return nil,err}
 d,err:=decision.New(trader);if err!=nil{return nil,err}
 s,err:=reservation.New(trader);if err!=nil{return nil,err}
 a,err:=policyservice.NewDelivery(delivery);if err!=nil{return nil,err}
 g,err:=gateway.NewPolicyDelivery(engine,c.Admission,s,d,a,map[string]gateway.Route{"mock":{TenantID:c.Tenant,CampaignID:c.Campaign,ContractVersion:c.Contract,Currency:c.Currency}},c.Tenant,c.Version,c.DBTimeout);if err!=nil{return nil,err}
 h,err:=policyBilling(c,billing);if err!=nil{return nil,err}
 return policyHTTP(g,h,trader,delivery,billing),nil
}

func policyBilling(c PolicyConfig,billing *sql.DB)(http.Handler,error){
 b,err:=policyservice.NewBilling(billing);if err!=nil{return nil,err}
 return impression.New(b,map[string]impression.Credential{c.KeyID:{TenantID:c.Tenant,CreativeID:c.Creative,Secret:c.Secret}},c.Admission,c.DBTimeout)
}

func policyHTTP(auction,billingHandler http.Handler,trader,delivery,billing *sql.DB)http.Handler{
 metrics:=observe.New(observe.Pools{Trader:trader,Delivery:delivery,Billing:billing})
 business:=metrics.Wrap(policyMux(auction,billingHandler))
 return http.HandlerFunc(func(w http.ResponseWriter,r *http.Request){
  if r.URL.Path=="/metrics"{metrics.ServeHTTP(w,r);return}
  business.ServeHTTP(w,r)
 })
}
