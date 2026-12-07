package configsnapshot

import (
 "bytes"
 "context"
 "crypto/sha256"
 "encoding/hex"
 "encoding/json"
 "errors"
 "net"
 "net/url"
 "strconv"
 "time"

 "github.com/avaargsh/adtech-platform/internal/producerkey"
)

const MaxRuntimeBytes = 4096
const runtimeFormat = "adtech.synthetic-runtime/v1"

// RuntimeDraft represents only the supported single-mock-adapter demo.
// CredentialRevision is trusted external metadata, never secret material.
// The caller is responsible for binding the actual credential to that revision.
type RuntimeDraft struct {
 Endpoint, KeyID, CredentialRevision string
 Admission, Fanout int
 DemandTimeout, DBTimeout time.Duration
}

type runtimeDocument struct {
 Format string `json:"format"`
 TenantID string `json:"tenant_id"`
 SnapshotVersion string `json:"snapshot_version"`
 AuctionBehavior string `json:"auction_behavior"`
 AdapterBehavior string `json:"adapter_behavior"`
 BidderID string `json:"bidder_id"`
 Endpoint string `json:"endpoint"`
 KeyID string `json:"key_id"`
 CredentialRevision string `json:"credential_revision"`
 Admission int `json:"admission"`
 Fanout int `json:"fanout"`
 DemandTimeout time.Duration `json:"demand_timeout_ns"`
 DBTimeout time.Duration `json:"db_timeout_ns"`
}

// RuntimeManifest owns its canonical bytes. This is content identity of a
// supported synthetic configuration, not evidence of runtime adoption.
type RuntimeManifest struct {
 tenant, version string
 canonical []byte
}

func(m *RuntimeManifest) TenantID()string{return m.tenant}
func(m *RuntimeManifest) Version()string{return m.version}
func(m *RuntimeManifest) Canonical()[]byte{return append([]byte(nil),m.canonical...)}

func validRuntimeEndpoint(raw string)bool{
 if len(raw)>256{return false}
 u,err:=url.Parse(raw)
 if err!=nil||u.Scheme!="http"||u.User!=nil||u.Path!="/bid"||u.RawPath!=""||u.RawQuery!=""||u.ForceQuery||u.Fragment!=""||u.Opaque!=""{return false}
 ip:=net.ParseIP(u.Hostname())
 if ip==nil||!ip.IsLoopback(){return false}
 port,err:=strconv.Atoi(u.Port())
 if err!=nil||port<1||port>65535{return false}
 return raw=="http://"+net.JoinHostPort(ip.String(),strconv.Itoa(port))+"/bid"
}

// CompileRuntime validates the partial snapshot and supported runtime fields.
// The fixed behavior identifiers must change when their semantic contracts
// change. No credential value or hash is accepted by this API.
func CompileRuntime(s *Snapshot,d RuntimeDraft)(*RuntimeManifest,error){
 if s==nil{return nil,errors.New("missing runtime projection")}
 verified,err:=Restore(s.TenantID(),s.Version(),s.Canonical())
 if err!=nil{return nil,err}
 routes:=verified.Routes()
 if len(routes)!=1||routes[0].BidderID!="mock"{return nil,errors.New("unsupported runtime routes")}
 if !validRuntimeEndpoint(d.Endpoint)||!producerkey.Valid(d.KeyID)||!validID(d.CredentialRevision)||
  d.Admission<1||d.Admission>4096||d.Fanout<1||d.Fanout>64||
  d.DemandTimeout<=0||d.DemandTimeout>time.Second||d.DBTimeout<=0||d.DBTimeout>2*time.Second{
  return nil,errors.New("invalid synthetic runtime configuration")
 }
 doc:=runtimeDocument{Format:runtimeFormat,TenantID:verified.TenantID(),SnapshotVersion:verified.Version(),
  AuctionBehavior:"first-price-v1",AdapterBehavior:"private-http-dsp-v1",BidderID:"mock",
  Endpoint:d.Endpoint,KeyID:d.KeyID,CredentialRevision:d.CredentialRevision,
  Admission:d.Admission,Fanout:d.Fanout,DemandTimeout:d.DemandTimeout,DBTimeout:d.DBTimeout}
 raw,err:=json.Marshal(doc)
 if err!=nil{return nil,err}
 if len(raw)>MaxRuntimeBytes{return nil,errors.New("runtime manifest exceeds bound")}
 digest:=sha256.Sum256(raw)
 return &RuntimeManifest{tenant:doc.TenantID,version:"runtime-sha256:"+hex.EncodeToString(digest[:]),canonical:raw},nil
}

// RestoreRuntime requires independently trusted tenant/version metadata
// and the exact verified projection. Recompile and compare all bytes,
// rather than normalizing ambiguous or malformed persisted input.
func RestoreRuntime(s *Snapshot,expectedTenant,expectedVersion string,raw []byte)(*RuntimeManifest,error){
 if !validID(expectedTenant)||len(expectedVersion)!=79||len(raw)==0||len(raw)>MaxRuntimeBytes{
  return nil,errors.New("invalid runtime restore bounds")
 }
 if s==nil||s.TenantID()!=expectedTenant{return nil,errors.New("runtime projection tenant mismatch")}
 var doc runtimeDocument
 if err:=json.Unmarshal(raw,&doc);err!=nil{return nil,errors.New("invalid runtime manifest document")}
 m,err:=CompileRuntime(s,RuntimeDraft{Endpoint:doc.Endpoint,KeyID:doc.KeyID,CredentialRevision:doc.CredentialRevision,
  Admission:doc.Admission,Fanout:doc.Fanout,DemandTimeout:doc.DemandTimeout,DBTimeout:doc.DBTimeout})
 if err!=nil{return nil,err}
 if m.Version()!=expectedVersion||!bytes.Equal(m.canonical,raw){return nil,errors.New("runtime manifest identity mismatch")}
 return m,nil
}

// InstallVerified is the typed orchestration entry point. The underlying
// trusted Install/SQL capability still exists; this is not an authorization
// boundary against a privileged caller or an activation confirmation.
func(p *PolicyInstaller) InstallVerified(ctx context.Context,m *RuntimeManifest,s *Snapshot)(int,error){
 if m==nil{return 0,errors.New("missing runtime manifest")}
 verified,err:=RestoreRuntime(s,m.TenantID(),m.Version(),m.Canonical())
 if err!=nil{return 0,err}
 if p==nil||p.db==nil{return 0,errors.New("missing policy installer database")}
 return p.Install(ctx,verified.Version(),s)
}

// Draft returns the exact supported runtime settings only after revalidating
// the manifest against independently trusted identity and projection. It
// exposes credential references, never credential values.
func(m *RuntimeManifest) Draft(s *Snapshot,expectedTenant,expectedVersion string)(RuntimeDraft,error){
 if m==nil||m.TenantID()!=expectedTenant||m.Version()!=expectedVersion{
  return RuntimeDraft{},errors.New("runtime manifest metadata mismatch")
 }
 verified,err:=RestoreRuntime(s,expectedTenant,expectedVersion,m.Canonical())
 if err!=nil{return RuntimeDraft{},err}
 var doc runtimeDocument
 if err:=json.Unmarshal(verified.canonical,&doc);err!=nil{return RuntimeDraft{},errors.New("invalid verified runtime document")}
 return RuntimeDraft{Endpoint:doc.Endpoint,KeyID:doc.KeyID,CredentialRevision:doc.CredentialRevision,
  Admission:doc.Admission,Fanout:doc.Fanout,DemandTimeout:doc.DemandTimeout,DBTimeout:doc.DBTimeout},nil
}
