package demo

import (
	"context"
	"errors"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/avaargsh/adtech-platform/internal/configsnapshot"
)

func policyManifestFixture(t *testing.T, tenant, endpoint string) (*configsnapshot.Snapshot, configsnapshot.RuntimeDraft) {
	t.Helper()
	s, err := configsnapshot.Compile(configsnapshot.Draft{TenantID: tenant, Routes: []configsnapshot.Route{
		{BidderID: "mock", CampaignID: "campaign", ContractVersion: "contract-v2", Currency: "USD",
			PublisherID: "publisher", CreativeID: "creative", FeeBPS: 1500, TTLSeconds: 300},
	}})
	if err != nil {
		t.Fatal(err)
	}
	return s, configsnapshot.RuntimeDraft{Endpoint: endpoint, KeyID: "producer-A_1", CredentialRevision: "rev1",
		Admission: 9, Fanout: 3, DemandTimeout: 600 * time.Millisecond, DBTimeout: 2 * time.Second}
}

func TestPreparePolicyRuntime(t *testing.T) {
	ctx := context.Background()
	s, d := policyManifestFixture(t, "tenant", "http://127.0.0.1:8080/bid")
	m, err := configsnapshot.CompileRuntime(s, d)
	if err != nil { t.Fatal(err) }
	ref := CredentialReference{Tenant:"tenant",KeyID:d.KeyID,Revision:d.CredentialRevision}
	secret := []byte("0123456789abcdef0123456789abcdef")
	calls := 0
	resolver := func(_ context.Context, got CredentialReference) (CredentialMaterial, error) {
		calls++
		if got != ref { t.Fatal("resolver identity mismatch") }
		return CredentialMaterial{Reference:got,Secret:secret},nil
	}
	p, err := PreparePolicyRuntime(ctx, "tenant", m.Version(), m, s, resolver)
	if err != nil || p == nil || calls != 1 { t.Fatalf("prepare failed: %v",err) }
	want := PolicyConfig{Endpoint:d.Endpoint,Tenant:"tenant",Campaign:"campaign",Contract:"contract-v2",
		Version:m.Version(),Currency:"USD",Creative:"creative",KeyID:d.KeyID,Secret:append([]byte(nil),secret...),
		Admission:d.Admission,Fanout:d.Fanout,DemandTimeout:d.DemandTimeout,DBTimeout:d.DBTimeout}
	secret[0] = 'x'
	if !reflect.DeepEqual(p.config,want) { t.Fatal("prepared runtime settings or secret ownership mismatch") }
	other,_:=policyManifestFixture(t,"other",d.Endpoint)
	for _,bad:=range []struct{tenant,version string; m *configsnapshot.RuntimeManifest; s *configsnapshot.Snapshot}{
		{"other",m.Version(),m,s},
		{"tenant","runtime-sha256:"+strings.Repeat("0",64),m,s},
		{"tenant",m.Version(),m,other},
		{"tenant",m.Version(),nil,s},
		{"tenant",m.Version(),m,nil},
	}{
		if got,err:=PreparePolicyRuntime(ctx,bad.tenant,bad.version,bad.m,bad.s,resolver);err==nil||got!=nil{t.Fatal("incorrect manifest or projection prepared")}
	}
	if calls!=1{t.Fatal("invalid manifest called credential resolver")}
	for _,bad:=range []CredentialMaterial{
		{Reference:CredentialReference{Tenant:"other",KeyID:ref.KeyID,Revision:ref.Revision},Secret:secret},
		{Reference:CredentialReference{Tenant:ref.Tenant,KeyID:"other",Revision:ref.Revision},Secret:secret},
		{Reference:CredentialReference{Tenant:ref.Tenant,KeyID:ref.KeyID,Revision:"rev2"},Secret:secret},
		{Reference:ref,Secret:[]byte("short")},
		{Reference:ref,Secret:make([]byte,129)},
	}{
		if got,err:=PreparePolicyRuntime(ctx,"tenant",m.Version(),m,s,func(context.Context,CredentialReference)(CredentialMaterial,error){return bad,nil});err==nil||got!=nil{t.Fatal("wrong credential material prepared")}
	}
	got,err:=PreparePolicyRuntime(ctx,"tenant",m.Version(),m,s,func(context.Context,CredentialReference)(CredentialMaterial,error){return CredentialMaterial{},errors.New("sensitive-provider-detail")})
	if err==nil||got!=nil||strings.Contains(err.Error(),"sensitive-provider-detail"){t.Fatal("resolver error not sanitized")}
	cancelled,cancel:=context.WithCancel(ctx);cancel()
	if got,err:=PreparePolicyRuntime(cancelled,"tenant",m.Version(),m,s,resolver);err==nil||got!=nil||calls!=1{t.Fatal("cancelled preparation resolved credential")}
	if h,err:=p.BuildHandler(ctx,nil,nil,nil);err==nil||h!=nil{t.Fatal("missing pools accepted")}
}

func TestPreparePolicyRuntimeCancellationDuringCredentialResolution(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	s, d := policyManifestFixture(t, "tenant", "http://127.0.0.1:8080/bid")
	m, err := configsnapshot.CompileRuntime(s, d)
	if err != nil {
		t.Fatal(err)
	}
	calls := 0
	p, err := PreparePolicyRuntime(ctx, "tenant", m.Version(), m, s, func(_ context.Context, ref CredentialReference) (CredentialMaterial, error) {
		calls++
		cancel()
		return CredentialMaterial{Reference: ref, Secret: make([]byte, 32)}, nil
	})
	if p != nil || !errors.Is(err, context.Canceled) || calls != 1 {
		t.Fatalf("cancelled resolver returned usable runtime: prepared=%t calls=%d err=%v", p != nil, calls, err)
	}
	if p, err := PreparePolicyRuntime(context.Background(), "tenant", m.Version(), m, s, nil); p != nil || err == nil {
		t.Fatal("missing credential resolver accepted")
	}
}
