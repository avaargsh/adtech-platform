package impression

import (
 "context"
 "crypto/hmac"
 "crypto/sha256"
 "encoding/hex"
 "errors"
 "io"
 "net/http"
 "net/http/httptest"
 "strconv"
 "strings"
 "testing"
 "time"

 "github.com/avaargsh/adtech-platform/internal/policyservice"
)

type postFunc func(context.Context,policyservice.Impression)error
func(f postFunc)Post(ctx context.Context,e policyservice.Impression)error{return f(ctx,e)}

const body = `{"tenant_id":"t","auction_id":"a","impression_id":"i","authorization_id":"12345678-1234-4234-8234-123456789abc","event_id":"e","creative_id":"creative","occurred_at":"2026-01-01T00:00:00.123456Z"}`

func signedRequest(raw,keyID string,key []byte,ts time.Time)*http.Request{
 r:=httptest.NewRequest("POST","/v1/impressions",strings.NewReader(raw))
 stamp:=strconv.FormatInt(ts.Unix(),10)
 mac:=hmac.New(sha256.New,key)
 mac.Write([]byte("adtech-impression-v1\n"+keyID+"\n"+stamp+"\n"))
 mac.Write([]byte(raw))
 r.Header.Set("Content-Type","application/json")
 r.Header.Set("X-Adtech-Key-ID",keyID)
 r.Header.Set("X-Adtech-Timestamp",stamp)
 r.Header.Set("X-Adtech-Signature",hex.EncodeToString(mac.Sum(nil)))
 return r
}

func TestAuthenticatedIngress(t *testing.T){
 key:=[]byte("0123456789abcdef0123456789abcdef")
 signingKey:=append([]byte(nil),key...)
 now:=time.Date(2026,1,1,0,0,1,0,time.UTC)
 calls:=0
 var got policyservice.Impression
 failure:=false
 h,err:=New(postFunc(func(_ context.Context,e policyservice.Impression)error{calls++;got=e;if failure{return errors.New("unknown commit")};return nil}),
 map[string]Credential{"producer":{TenantID:"t",CreativeID:"creative",Secret:key}},8,time.Second)
 if err!=nil{t.Fatal(err)}
 h.now=func()time.Time{return now}
 key[0]='x' // caller mutation cannot change trusted snapshot.
 send:=func(r *http.Request,want int){t.Helper();w:=httptest.NewRecorder();h.ServeHTTP(w,r);if w.Code!=want{t.Fatalf("status %d want %d body=%s",w.Code,want,w.Body.String())}}
 send(signedRequest(body,"producer",signingKey,now),200)
 if calls!=1||got.Key.TenantID!="t"||got.EventID!="e"||got.CreativeID!="creative"{t.Fatalf("wrong evidence %+v",got)}
 digest:=sha256.Sum256([]byte(body))
 if got.PayloadSHA256!=hex.EncodeToString(digest[:]){t.Fatal("body digest mismatch")}
 send(signedRequest(body,"producer",signingKey,now.Add(time.Second)),200)
 if calls!=2{t.Fatal("exact replay did not reach authoritative billing")}
 r:=signedRequest(body,"producer",signingKey,now);r.Header.Set("X-Adtech-Signature",strings.Repeat("0",64));send(r,401)
 r=signedRequest(body,"producer",signingKey,now);r.Header.Add("X-Adtech-Key-ID","producer");send(r,401)
 send(signedRequest(body,"unknown",signingKey,now),401)
 send(signedRequest(body,"producer",signingKey,now.Add(-301*time.Second)),401)
 send(signedRequest(body,"producer",signingKey,now.Add(31*time.Second)),401)
 r=signedRequest(body,"producer",signingKey,now);r.Body=io.NopCloser(strings.NewReader(strings.Replace(body,`"event_id":"e"`,`"event_id":"x"`,1)));send(r,401)
 send(signedRequest(strings.Replace(body,`"tenant_id":"t"`,`"tenant_id":"other"`,1),"producer",signingKey,now),403)
 send(signedRequest(strings.Replace(body,`"creative_id":"creative"`,`"creative_id":"other"`,1),"producer",signingKey,now),403)
 for _,raw:=range []string{
 strings.Replace(body,`"event_id":"e"`,`"event_id":"e","event_id":"x"`,1),
 strings.Replace(body,`"event_id":"e"`,`"event_id":"e","fee_bps":0`,1),
 strings.Replace(body,`"event_id":"e"`,`"event_id":null`,1),
 body+"{}",
 strings.Replace(body,".123456Z",".1234567Z",1),
 }{send(signedRequest(raw,"producer",signingKey,now),400)}
 if calls!=2{t.Fatalf("rejected input reached billing: %d",calls)}
 failure=true
 send(signedRequest(body,"producer",signingKey,now),503)
}
