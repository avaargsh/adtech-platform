package configsnapshot

import (
 "strings"
 "testing"
)

func fixture() Draft {
 return Draft{TenantID:"tenant", Routes:[]Route{
  {BidderID:"dsp-b",CampaignID:"c",ContractVersion:"v1",Currency:"USD",PublisherID:"pub",CreativeID:"creative-b",FeeBPS:1500,TTLSeconds:300},
  {BidderID:"dsp-a",CampaignID:"c",ContractVersion:"v1",Currency:"USD",PublisherID:"pub",CreativeID:"creative-a",FeeBPS:0,TTLSeconds:1},
 }}
}

func TestOrderIndependentCanonicalIdentity(t *testing.T) {
 d:=fixture()
 a,err:=Compile(d);if err!=nil{t.Fatal(err)}
 d.Routes[0],d.Routes[1]=d.Routes[1],d.Routes[0]
 b,err:=Compile(d);if err!=nil{t.Fatal(err)}
 if a.Version()!=b.Version()||string(a.Canonical())!=string(b.Canonical()){t.Fatal("order changed identity")}
 if !strings.HasPrefix(a.Version(),"sha256:")||len(a.Version())!=71{t.Fatalf("invalid version %q",a.Version())}
 if got:=a.Routes();len(got)!=2||got[0].BidderID!="dsp-a"||got[1].BidderID!="dsp-b"{t.Fatalf("not canonical %+v",got)}
}

func TestSnapshotOwnsItsContent(t *testing.T){
 d:=fixture()
 s,err:=Compile(d);if err!=nil{t.Fatal(err)}
 before:=string(s.Canonical())
 version:=s.Version()
 d.Routes[0].CreativeID="mutated"
 routes:=s.Routes();routes[0].CampaignID="mutated"
 raw:=s.Canonical();raw[0]='x'
 if string(s.Canonical())!=before||s.Version()!=version||s.Routes()[0].CampaignID!="c"{t.Fatal("snapshot aliased mutable input/output")}
 if s.TenantID()!="tenant"{t.Fatal("tenant identity changed")}
}

func TestEveryBoundFieldChangesVersion(t *testing.T){
 orig,err:=Compile(fixture());if err!=nil{t.Fatal(err)}
 cases:=map[string]func(*Draft){
  "tenant":func(d *Draft){d.TenantID="tenant2"},
  "bidder":func(d *Draft){d.Routes[0].BidderID="dsp-c"},
  "campaign":func(d *Draft){d.Routes[0].CampaignID="c2"},
  "contract":func(d *Draft){d.Routes[0].ContractVersion="v2"},
  "currency":func(d *Draft){for i:=range d.Routes{d.Routes[i].Currency="EUR"}},
  "publisher":func(d *Draft){d.Routes[0].PublisherID="pub2"},
  "creative":func(d *Draft){d.Routes[0].CreativeID="creative2"},
  "fee":func(d *Draft){d.Routes[0].FeeBPS=1501},
  "ttl":func(d *Draft){d.Routes[0].TTLSeconds=299},
  "remove":func(d *Draft){d.Routes=d.Routes[:1]},
 }
 for name,change:=range cases{t.Run(name,func(t *testing.T){
  d:=fixture();change(&d);s,err:=Compile(d);if err!=nil{t.Fatal(err)}
  if s.Version()==orig.Version(){t.Fatal("semantic change did not alter version")}
 })}
}

func TestInvalidConfigurationFailsClosed(t *testing.T){
 cases:=map[string]func(*Draft){
  "empty tenant":func(d *Draft){d.TenantID=""},
  "space":func(d *Draft){d.Routes[0].BidderID="dsp b"},
  "nul":func(d *Draft){d.Routes[0].CampaignID="c\x00"},
  "long ID":func(d *Draft){d.Routes[0].CreativeID=strings.Repeat("a",129)},
  "empty policy":func(d *Draft){d.Routes[0].PublisherID=""},
  "empty routes":func(d *Draft){d.Routes=nil},
  "too many":func(d *Draft){d.Routes=make([]Route,MaxRoutes+1)},
  "duplicate bidder":func(d *Draft){d.Routes[0].BidderID=d.Routes[1].BidderID},
  "lowercase currency":func(d *Draft){d.Routes[0].Currency="usd"},
  "mixed account currency":func(d *Draft){d.Routes[0].Currency="EUR"},
  "negative fee":func(d *Draft){d.Routes[0].FeeBPS=-1},
  "excess fee":func(d *Draft){d.Routes[0].FeeBPS=10001},
  "zero TTL":func(d *Draft){d.Routes[0].TTLSeconds=0},
  "excess TTL":func(d *Draft){d.Routes[0].TTLSeconds=301},
 }
 for name,change:=range cases{t.Run(name,func(t *testing.T){
  d:=fixture();change(&d);s,err:=Compile(d)
  if err==nil||s!=nil{t.Fatal("invalid draft returned snapshot")}
 })}
}

// The v1 wire representation is an immutable compatibility contract. A
// semantically equivalent re-encoding must use a new format version.
func TestV1CanonicalGoldenVector(t *testing.T) {
 const wantCanonical = `{"format":"adtech.route-policy/v1","tenant_id":"tenant","routes":[{"bidder_id":"dsp-a","campaign_id":"c","contract_version":"v1","currency":"USD","publisher_id":"pub","creative_id":"creative-a","fee_bps":0,"ttl_seconds":1},{"bidder_id":"dsp-b","campaign_id":"c","contract_version":"v1","currency":"USD","publisher_id":"pub","creative_id":"creative-b","fee_bps":1500,"ttl_seconds":300}]}`
 const wantVersion = "sha256:b579f9c6907e528c24677e59b89537a3e3678f6c0eaae83b17222e06fc9edd9c"
 s, err := Compile(fixture())
 if err != nil { t.Fatal(err) }
 if got := string(s.Canonical()); got != wantCanonical { t.Fatalf("v1 encoding drift: got %q want %q", got, wantCanonical) }
 if got := s.Version(); got != wantVersion { t.Fatalf("v1 digest drift: got %q want %q", got, wantVersion) }
}
