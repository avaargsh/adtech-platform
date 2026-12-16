// Package gateway exposes a private synthetic auction endpoint.
// A candidate is not a delivery authorization or financial commitment.
package gateway

import (
 "context"
 "encoding/json"
 "errors"
 "io"
 "mime"
 "net/http"
 "strings"

 "github.com/avaargsh/adtech-platform/internal/auction"
 "github.com/avaargsh/adtech-platform/internal/demand"
 "github.com/avaargsh/adtech-platform/internal/rtbprice"
 "github.com/avaargsh/adtech-platform/internal/reservation"
)

const MaxRequestBytes = 16 << 10
const MaxInFlight = 4096

type Gateway struct {
 engine *demand.Engine
 slots chan struct{}
 budget *budgetConfig
 durable *durableConfig
}

// New bounds concurrent admitted requests per gateway instance.
func New(engine *demand.Engine, limit int)(*Gateway,error){
 if engine==nil||limit<1||limit>MaxInFlight{return nil,errors.New("invalid gateway configuration")}
 return &Gateway{engine:engine,slots:make(chan struct{},limit)},nil
}

type result struct{
 AuctionID string `json:"auction_id"`
 ImpressionID string `json:"impression_id"`
 Status string `json:"status"`
 BidderID string `json:"bidder_id,omitempty"`
 BidID string `json:"bid_id,omitempty"`
 Currency string `json:"currency"`
 Price auction.Price `json:"price_micro_cpm,omitempty"`
 TimedOut bool `json:"timed_out"`
 DeliveryAuthorized bool `json:"delivery_authorized"`
 AuthorizationID string `json:"authorization_id,omitempty"`
}

func (g *Gateway) ServeHTTP(w http.ResponseWriter,r *http.Request){
 w.Header().Set("Cache-Control","no-store")
 if r.URL.Path!="/v1/auction"{http.NotFound(w,r);return}
 if r.Method!=http.MethodPost{w.Header().Set("Allow","POST");http.Error(w,"method not allowed",405);return}
 media,_,err:=mime.ParseMediaType(r.Header.Get("Content-Type"))
 if err!=nil||media!="application/json"{http.Error(w,"unsupported media type",415);return}
 if r.ContentLength>MaxRequestBytes{http.Error(w,"request too large",413);return}
 select{
 case g.slots<-struct{}{}:
  defer func(){<-g.slots}()
 default:
  http.Error(w,"gateway overloaded",503);return
 }
 r.Body=http.MaxBytesReader(w,r.Body,MaxRequestBytes)
 defer r.Body.Close()
 req,err:=decodeRequest(r.Body)
 if err!=nil{
  var tooLarge *http.MaxBytesError
  if errors.As(err,&tooLarge){http.Error(w,"request too large",413);return}
  http.Error(w,"invalid auction request",400);return
 }
 if g.durable!=nil{
  out,err:=g.durableAuction(r.Context(),req)
  if err!=nil{
   http.Error(w,"durable auction unavailable",503);return
  }
  if r.Context().Err()!=nil{http.Error(w,"request canceled or expired",408);return}
  w.Header().Set("Content-Type","application/json")
  _=json.NewEncoder(w).Encode(out)
  return
 }
 res,err:=g.engine.Query(r.Context(),req)
 if err!=nil{
  if errors.Is(err,context.Canceled)||errors.Is(err,context.DeadlineExceeded){http.Error(w,"request canceled or expired",408);return}
  http.Error(w,"auction unavailable",503);return
 }
 bid,ok,err:=auction.Clear(req.Auction,res.Bids)
 if err!=nil{http.Error(w,"clearing unavailable",503);return}
 if r.Context().Err()!=nil{http.Error(w,"request canceled or expired",408);return}
 out:=result{AuctionID:req.AuctionID,ImpressionID:req.ImpressionID,Status:"NO_FILL",Currency:req.Auction.Currency,TimedOut:res.TimedOut}
 if ok{
  if g.budget==nil{
   out.Status="CANDIDATE"
  }else{
   state,err:=g.budget.reserveWinner(r.Context(),req,bid)
   if err!=nil{
    http.Error(w,"budget outcome unavailable",503);return
   }
   if state==reservation.Reserved{out.Status="BUDGET_RESERVED"}else{ok=false}
  }
  if ok{out.BidderID=bid.BidderID;out.BidID=bid.BidID;out.Price=bid.Price}
 }
 if r.Context().Err()!=nil{http.Error(w,"request canceled or expired",408);return}
 w.Header().Set("Content-Type","application/json")
 _=json.NewEncoder(w).Encode(out)
}

func decodeRequest(body io.Reader)(demand.Request,error){
 var req demand.Request
 invalid:=errors.New("invalid private auction request")
 d:=json.NewDecoder(body)
 token,err:=d.Token()
 if err!=nil{return req,err}
 if token!=json.Delim('{'){return req,invalid}
 fields:=make(map[string]json.RawMessage,4)
 for d.More(){
  token,err:=d.Token()
  if err!=nil{return req,err}
  k,ok:=token.(string)
  if !ok{return req,invalid}
  switch k{case "auction_id","impression_id","currency","floor":default:return req,invalid}
  if _,exists:=fields[k];exists{return req,invalid}
  var raw json.RawMessage
  if err:=d.Decode(&raw);err!=nil{return req,err}
  fields[k]=raw
 }
 token,err=d.Token()
 if err!=nil{return req,err}
 if token!=json.Delim('}')||len(fields)!=4{return req,invalid}
 if _,err=d.Token();err!=io.EOF{if err!=nil{return req,err};return req,invalid}
 var ok bool
 req.AuctionID,ok=decodeIdentity(fields["auction_id"])
 if !ok{return req,invalid}
 req.ImpressionID,ok=decodeIdentity(fields["impression_id"])
 if !ok{return req,invalid}
 if json.Unmarshal(fields["currency"],&req.Auction.Currency)!=nil{return req,invalid}
 price,err:=rtbprice.ParseCPM(fields["floor"])
 if err!=nil{return req,err}
 req.Auction.Floor=auction.Price(price)
 if _,_,err:=auction.Clear(req.Auction,nil);err!=nil{return req,err}
 return req,nil
}

// Reject NUL before routing: PostgreSQL text and impression evidence cannot represent it.
func validID(s string)bool{return len(s)>0&&len(s)<=128&&strings.TrimSpace(s)==s&&!strings.ContainsRune(s,0)}
