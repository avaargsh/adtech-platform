// Package impression provides a private authenticated synthetic evidence endpoint.
// HMAC authenticates the producer and exact body, not the physical display.
package impression

import (
 "context"
 "crypto/hmac"
 "crypto/sha256"
 "encoding/hex"
 "encoding/json"
 "errors"
 "io"
 "mime"
 "net/http"
 "regexp"
 "strconv"
 "strings"
 "time"
 "unicode/utf8"

 "github.com/avaargsh/adtech-platform/internal/policyservice"
 "github.com/avaargsh/adtech-platform/internal/producerkey"
 "github.com/avaargsh/adtech-platform/internal/wireidentity"
)

const MaxBody = 16 << 10
const MaxCredentials = 1024
type Poster interface { Post(context.Context,policyservice.Impression)error }
type Credential struct { TenantID string; CreativeID string; Secret []byte }
type Handler struct {
 poster Poster
 credentials map[string]Credential
 slots chan struct{}
 timeout time.Duration
 now func()time.Time
}
var uuidPattern=regexp.MustCompile("^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$")
var hexPattern=regexp.MustCompile("^[0-9a-f]{64}$")
func validID(s string)bool{return wireidentity.Valid(s)}
func New(p Poster,credentials map[string]Credential,limit int,timeout time.Duration)(*Handler,error){
 if p==nil||len(credentials)==0||len(credentials)>MaxCredentials||limit<1||limit>4096||timeout<=0||timeout>5*time.Second{return nil,errors.New("invalid impression configuration")}
 snapshot:=make(map[string]Credential,len(credentials))
 for id,c:=range credentials{
  if !producerkey.Valid(id)||!validID(c.TenantID)||!validID(c.CreativeID)||len(c.Secret)<32||len(c.Secret)>128{return nil,errors.New("invalid producer credential")}
  c.Secret=append([]byte(nil),c.Secret...)
  snapshot[id]=c
 }
 return &Handler{poster:p,credentials:snapshot,slots:make(chan struct{},limit),timeout:timeout,now:time.Now},nil
}
func header(r *http.Request,name string)string{
 v:=r.Header.Values(name)
 if len(v)!=1{return ""}
 return v[0]
}
func(h *Handler) authenticate(r *http.Request,raw []byte)(Credential,bool){
 id,stamp,sig:=header(r,"X-Adtech-Key-ID"),header(r,"X-Adtech-Timestamp"),header(r,"X-Adtech-Signature")
 c,ok:=h.credentials[id]
 if !ok||!producerkey.Valid(id)||!hexPattern.MatchString(sig)||len(stamp)>12{return Credential{},false}
 sec,err:=strconv.ParseInt(stamp,10,64)
 if err!=nil||sec<=0||strconv.FormatInt(sec,10)!=stamp{return Credential{},false}
 age:=h.now().Sub(time.Unix(sec,0))
 if age>300*time.Second||age < -30*time.Second{return Credential{},false}
 decoded,err:=hex.DecodeString(sig);if err!=nil{return Credential{},false}
 mac:=hmac.New(sha256.New,c.Secret)
 mac.Write([]byte("adtech-impression-v1\n"+id+"\n"+stamp+"\n"))
 mac.Write(raw)
 if !hmac.Equal(mac.Sum(nil),decoded){return Credential{},false}
 return c,true
}
func decode(raw []byte)(policyservice.Impression,error){
 var e policyservice.Impression
 invalid:=errors.New("invalid impression")
 if !utf8.Valid(raw){return e,invalid}
 d:=json.NewDecoder(strings.NewReader(string(raw)))
 token,err:=d.Token();if err!=nil||token!=json.Delim('{'){return e,invalid}
 fields:=make(map[string]string,7)
 for d.More(){
  token,err:=d.Token();if err!=nil{return e,invalid}
  k,ok:=token.(string);if !ok{return e,invalid}
  switch k{case "tenant_id","auction_id","impression_id","authorization_id","event_id","creative_id","occurred_at":default:return e,invalid}
  if _,exists:=fields[k];exists{return e,invalid}
  var v json.RawMessage
  if err:=d.Decode(&v);err!=nil{return e,invalid}
  decoded,ok:=wireidentity.Decode(v);if !ok{return e,invalid}
  fields[k]=decoded
 }
 token,err=d.Token();if err!=nil||token!=json.Delim('}')||len(fields)!=7{return e,invalid}
 if _,err=d.Token();err!=io.EOF{return e,invalid}
 id:=fields["authorization_id"]
 if !uuidPattern.MatchString(id)||id=="00000000-0000-0000-0000-000000000000"{return e,invalid}
 occurred,err:=time.Parse(time.RFC3339Nano,fields["occurred_at"])
 if err!=nil||occurred.IsZero()||occurred.Year()<1||occurred.Year()>9999||occurred.Nanosecond()%1000!=0{return e,invalid}
 // Require canonical UTC microsecond-or-coarser representation, with no
 // alternate offsets or hidden sub-nanosecond rounding.
 if occurred.UTC().Format(time.RFC3339Nano)!=fields["occurred_at"]{return e,invalid}
 digest:=sha256.Sum256(raw)
 e=policyservice.Impression{Key:policyservice.Key{TenantID:fields["tenant_id"],AuctionID:fields["auction_id"],ImpressionID:fields["impression_id"]},AuthorizationID:id,EventID:fields["event_id"],CreativeID:fields["creative_id"],OccurredAt:occurred.UTC(),PayloadSHA256:hex.EncodeToString(digest[:])}
 return e,nil
}
func(h *Handler) ServeHTTP(w http.ResponseWriter,r *http.Request){
 w.Header().Set("Cache-Control","no-store")
 if r.URL.Path!="/v1/impressions"||r.URL.RawQuery!=""{http.NotFound(w,r);return}
 if r.Method!=http.MethodPost{w.Header().Set("Allow","POST");http.Error(w,"method not allowed",405);return}
 media,_,err:=mime.ParseMediaType(header(r,"Content-Type"))
 if err!=nil||media!="application/json"||len(r.Header.Values("Content-Encoding"))!=0{http.Error(w,"unsupported media",415);return}
 if r.ContentLength>MaxBody{http.Error(w,"request too large",413);return}
 select{case h.slots<-struct{}{}:defer func(){<-h.slots}();default:http.Error(w,"overloaded",503);return}
 r.Body=http.MaxBytesReader(w,r.Body,MaxBody)
 defer r.Body.Close()
 raw,err:=io.ReadAll(r.Body)
 if err!=nil{var large *http.MaxBytesError;if errors.As(err,&large){http.Error(w,"request too large",413);return};http.Error(w,"invalid body",400);return}
 c,ok:=h.authenticate(r,raw);if !ok{http.Error(w,"unauthorized",401);return}
 e,err:=decode(raw);if err!=nil{http.Error(w,"invalid impression",400);return}
 if c.TenantID!=e.Key.TenantID||c.CreativeID!=e.CreativeID{http.Error(w,"forbidden",403);return}
 ctx,cancel:=context.WithTimeout(r.Context(),h.timeout);defer cancel()
 if ctx.Err()!=nil{http.Error(w,"billing unavailable",503);return}
 if err:=h.poster.Post(ctx,e);err!=nil||ctx.Err()!=nil{http.Error(w,"billing unavailable",503);return}
 w.Header().Set("Content-Type","application/json")
 _,_=io.WriteString(w,"{\"status\":\"POSTED\"}\n")
}
