package configsnapshot

import (
 "bytes"
 "crypto/sha256"
 "fmt"
 "strings"
 "testing"
)

const goldenV1 = `{"format":"adtech.route-policy/v1","tenant_id":"tenant","routes":[{"bidder_id":"dsp-a","campaign_id":"c","contract_version":"v1","currency":"USD","publisher_id":"pub","creative_id":"creative-a","fee_bps":0,"ttl_seconds":1},{"bidder_id":"dsp-b","campaign_id":"c","contract_version":"v1","currency":"USD","publisher_id":"pub","creative_id":"creative-b","fee_bps":1500,"ttl_seconds":300}]}`

func contentVersion(raw []byte) string { return fmt.Sprintf("sha256:%x",sha256.Sum256(raw)) }

func TestV1GoldenAndRestore(t *testing.T) {
 s,err:=Compile(fixture());if err!=nil{t.Fatal(err)}
 if string(s.Canonical())!=goldenV1||s.Version()!=contentVersion([]byte(goldenV1)){t.Fatal("v1 encoding changed")}
 raw:=[]byte(goldenV1)
 got,err:=Restore("tenant",s.Version(),raw)
 if err!=nil{t.Fatal(err)}
 if got.TenantID()!=s.TenantID()||got.Version()!=s.Version()||!bytes.Equal(got.Canonical(),s.Canonical()){t.Fatal("restore mismatch")}
 raw[0]='x'
 if string(got.Canonical())!=goldenV1{t.Fatal("restored snapshot aliases input")}
}

func TestRestoreRequiresTrustedIdentity(t *testing.T){
 raw:=[]byte(goldenV1)
 version:=contentVersion(raw)
 for _,tc:=range []struct{tenant,version string;raw []byte}{
  {"other",version,raw},
  {"",version,raw},
  {"tenant","",raw},
  {"tenant",strings.ToUpper(version),raw},
  {"tenant",version,[]byte(strings.Replace(goldenV1,"creative-a","creative-x",1))},
  {"tenant",version,append(append([]byte(nil),raw...),0)},
 }{
  if got,err:=Restore(tc.tenant,tc.version,tc.raw);err==nil||got!=nil{t.Fatal("untrusted identity or bytes accepted")}
 }
}

// Rehash every malformed document: matching digest alone does not prove
// canonical encoding or a valid business configuration.
func TestRestoreRejectsNonCanonicalEvenWithMatchingDigest(t *testing.T){
 cases:=map[string]string{
  "leading space":" "+goldenV1,
  "trailing space":goldenV1+"\n",
  "second document":goldenV1+"{}",
  "unknown field":strings.Replace(goldenV1,`"tenant_id":`,`"unknown":1,"tenant_id":`,1),
  "duplicate key":strings.Replace(goldenV1,`"tenant_id":"tenant"`,`"tenant_id":"other","tenant_id":"tenant"`,1),
  "case alias":strings.Replace(goldenV1,`"tenant_id"`,`"TENANT_ID"`,1),
  "escaped ID":strings.Replace(goldenV1,`"dsp-a"`,`"dsp-\u0061"`,1),
  "missing zero":strings.Replace(goldenV1,`"fee_bps":0,`,"",1),
  "null zero":strings.Replace(goldenV1,`"fee_bps":0`,`"fee_bps":null`,1),
  "future format":strings.Replace(goldenV1,"adtech.route-policy/v1","adtech.route-policy/v2",1),
  "invalid TTL":strings.Replace(goldenV1,`"ttl_seconds":300`,`"ttl_seconds":301`,1),
  "duplicate bidder":strings.Replace(goldenV1,"dsp-b","dsp-a",1),
  "noninteger fee":strings.Replace(goldenV1,`"fee_bps":0`,`"fee_bps":0.0`,1),
  "empty routes":`{"format":"adtech.route-policy/v1","tenant_id":"tenant","routes":[]}`,
  "null":"null",
  "oversize":strings.Repeat(" ",MaxCanonicalBytes+1),
 }
 start:=strings.Index(goldenV1,"[{")+1
 split:=strings.Index(goldenV1,"},{")+1
 end:=strings.LastIndex(goldenV1,"]")
 cases["unsorted"]=goldenV1[:start]+goldenV1[split+1:end]+","+goldenV1[start:split]+goldenV1[end:]
 for name,body:=range cases{t.Run(name,func(t *testing.T){
  raw:=[]byte(body)
  if got,err:=Restore("tenant",contentVersion(raw),raw);err==nil||got!=nil{t.Fatal("accepted invalid canonical payload")}
 })}
}

func TestRestoreMaximumValidDraft(t *testing.T){
 id:=strings.Repeat("x",128)
 d:=Draft{TenantID:id}
 for i:=0;i<MaxRoutes;i++{d.Routes=append(d.Routes,Route{BidderID:fmt.Sprintf("%s%02d",id[:126],i),CampaignID:id,ContractVersion:id,Currency:"USD",PublisherID:id,CreativeID:id,FeeBPS:10000,TTLSeconds:300})}
 s,err:=Compile(d);if err!=nil{t.Fatal(err)}
 if len(s.Canonical())>MaxCanonicalBytes{t.Fatal("valid compile exceeds restore bound")}
 if _,err:=Restore(id,s.Version(),s.Canonical());err!=nil{t.Fatal(err)}
}
