// Package configsnapshot compiles a deliberately narrow trusted route/policy
// snapshot. It does not publish configuration or grant financial authority.
package configsnapshot

import (
 "crypto/sha256"
 "encoding/hex"
 "encoding/json"
 "errors"
 "fmt"
 "sort"
)

const MaxRoutes = 32
const format = "adtech.route-policy/v1"

type Route struct {
 BidderID string `json:"bidder_id"`
 CampaignID string `json:"campaign_id"`
 ContractVersion string `json:"contract_version"`
 Currency string `json:"currency"`
 PublisherID string `json:"publisher_id"`
 CreativeID string `json:"creative_id"`
 FeeBPS int `json:"fee_bps"`
 TTLSeconds int `json:"ttl_seconds"`
}
type Draft struct {
 TenantID string
 Routes []Route
}
type canonical struct {
 Format string `json:"format"`
 TenantID string `json:"tenant_id"`
 Routes []Route `json:"routes"`
}

// Snapshot owns its data; accessors return copies. Its version identifies
// only the route and policy fields in this format, not endpoints, credentials,
// DSP adapter behavior, or complete auction settings.
type Snapshot struct {
 tenant string
 routes []Route
 canonical []byte
 version string
}
func(s *Snapshot) TenantID()string{return s.tenant}
func(s *Snapshot) Version()string{return s.version}
func(s *Snapshot) Routes()[]Route{return append([]Route(nil),s.routes...)}
func(s *Snapshot) Canonical()[]byte{return append([]byte(nil),s.canonical...)}

// Limit new control-plane IDs to portable, exact, non-normalized ASCII.
// This intentionally rejects some legacy arbitrary strings.
func validID(s string)bool{
 if len(s)<1||len(s)>128{return false}
 for i:=0;i<len(s);i++{c:=s[i];if !(c>='a'&&c<='z'||c>='A'&&c<='Z'||c>='0'&&c<='9'||c=='-'||c=='_'||c=='.'||c==':'){return false}}
 return true
}
func validCurrency(s string)bool{
 if len(s)!=3{return false}
 for i:=0;i<3;i++{if s[i]<'A'||s[i]>'Z'{return false}}
 return true
}

// Compile rejects ambiguous routes and invalid policy bounds. The same
// semantic input produces a deterministic canonical JSON byte sequence and
// SHA-256 version. Currency is syntax-checked, not an ISO membership claim.
func Compile(d Draft)(*Snapshot,error){
 if !validID(d.TenantID)||len(d.Routes)<1||len(d.Routes)>MaxRoutes{return nil,errors.New("invalid tenant or route count")}
 routes:=append([]Route(nil),d.Routes...)
 bidders:=make(map[string]bool,len(routes))
 currencies:=make(map[string]string,len(routes))
 for i,r:=range routes{
  for _,id:=range []string{r.BidderID,r.CampaignID,r.ContractVersion,r.PublisherID,r.CreativeID}{if !validID(id){return nil,fmt.Errorf("route %d: invalid identity",i)}}
  if !validCurrency(r.Currency)||r.FeeBPS<0||r.FeeBPS>10000||r.TTLSeconds<1||r.TTLSeconds>300{return nil,fmt.Errorf("route %d: invalid policy bounds",i)}
  if bidders[r.BidderID]{return nil,fmt.Errorf("route %d: duplicate bidder",i)}
  bidders[r.BidderID]=true
  if c,ok:=currencies[r.CampaignID];ok&&c!=r.Currency{return nil,fmt.Errorf("route %d: inconsistent account currency",i)}
  currencies[r.CampaignID]=r.Currency
 }
 sort.Slice(routes,func(i,j int)bool{return routes[i].BidderID<routes[j].BidderID})
 raw,err:=json.Marshal(canonical{Format:format,TenantID:d.TenantID,Routes:routes})
 if err!=nil{return nil,err}
 digest:=sha256.Sum256(raw)
 return &Snapshot{tenant:d.TenantID,routes:routes,canonical:raw,version:"sha256:"+hex.EncodeToString(digest[:])},nil
}
