package main

import (
	"context"
	"database/sql"
	"encoding/hex"
	"errors"
	"net/http"
	"os"
	"time"

	"github.com/avaargsh/adtech-platform/internal/configsnapshot"
	"github.com/avaargsh/adtech-platform/internal/decision"
	"github.com/avaargsh/adtech-platform/internal/demo"
)

const (
	previewTenant = "preview"
	previewWorker = "preview-worker"
	previewRevision = "preview-v1"
	previewGeneration int64 = 1
	previewSetupTimeout = 90 * time.Second
)

// Each pool is owned by one deployment capability. Never expose a DSN or
// driver error at the command boundary. No admin DSN is used here.
func capabilityPools(prefix string, names ...string) (map[string]*sql.DB, func(), error) {
	pools := make(map[string]*sql.DB, len(names))
	seen := make(map[string]bool, len(names))
	closePools := func() { for _, db := range pools { _ = db.Close() } }
	for _, name := range names {
		dsn := os.Getenv(prefix + name + "_DSN")
		if dsn == "" || seen[dsn] {
			closePools()
			return nil, nil, errors.New("distinct database capability DSNs required")
		}
		seen[dsn] = true
		db, err := sql.Open("postgres", dsn)
		if err != nil {
			closePools()
			return nil, nil, errors.New("invalid database capability configuration")
		}
		db.SetMaxOpenConns(8)
		db.SetMaxIdleConns(4)
		db.SetConnMaxLifetime(5 * time.Minute)
		pools[name] = db
	}
	return pools, closePools, nil
}

func previewManifest() (*configsnapshot.Snapshot, *configsnapshot.RuntimeManifest, error) {
	s, err := configsnapshot.Compile(configsnapshot.Draft{TenantID: previewTenant, Routes: []configsnapshot.Route{{
		BidderID: "mock", CampaignID: "c", ContractVersion: "v1", Currency: "USD",
		PublisherID: "pub", CreativeID: "creative", FeeBPS: 1500, TTLSeconds: 60,
	}}})
	if err != nil { return nil, nil, err }
	m, err := configsnapshot.CompileRuntime(s, configsnapshot.RuntimeDraft{
		Endpoint: "http://127.0.0.1:8081/bid", KeyID: "producer", CredentialRevision: previewRevision,
		Admission: 64, Fanout: 16, DemandTimeout: time.Second, DBTimeout: 2 * time.Second,
	})
	return s, m, err
}

// configurePreview is the explicit operator action for the fixed disposable
// generation. It cannot start a listener, sign impressions or claim auctions.
// Exact retries are safe; it never selects a newer or different generation.
func configurePreview(parent context.Context) error {
	ctx, cancel := context.WithTimeout(parent, previewSetupTimeout)
	defer cancel()
	p, closePools, err := capabilityPools("ADTECH_PREVIEW_", "WRITER","READER","PUBLISHER","CONTROLLER","RUNTIME_WRITER","RUNTIME_READER","INSTALLER","VERIFIER","ACTIVATOR","PROJECTOR")
	if err != nil { return err }
	defer closePools()
	w, _ := configsnapshot.NewRegistryWriter(p["WRITER"])
	r, _ := configsnapshot.NewRegistryReader(p["READER"])
	pub, _ := configsnapshot.NewPublisher(p["PUBLISHER"])
	rw, _ := configsnapshot.NewRuntimeRegistryWriter(p["RUNTIME_WRITER"])
	rr, _ := configsnapshot.NewRuntimeRegistryReader(p["RUNTIME_READER"])
	i, _ := configsnapshot.NewPolicyInstaller(p["INSTALLER"])
	v, _ := configsnapshot.NewPolicyVerifier(p["VERIFIER"])
	c, err := configsnapshot.NewProjectionReconciler(p["CONTROLLER"], r, i, v)
	if err != nil { return err }
	a, err := configsnapshot.NewRuntimeActivator(p["ACTIVATOR"], rr)
	if err != nil { return err }
	projector, err := decision.NewEpochProjector(p["PROJECTOR"])
	if err != nil { return err }
	s, m, err := previewManifest()
	if err != nil { return err }
	if err := w.Put(ctx, s); err != nil { return errors.New("preview snapshot registration failed") }
	if err := rw.Put(ctx, m, s); err != nil { return errors.New("preview runtime registration failed") }
	g, err := pub.Request(ctx, "preview-desired-v1", 0, s)
	if err != nil || g != previewGeneration { return errors.New("preview publication failed") }
	if err := c.ReconcileRegistered(ctx, previewTenant, g, s.Version(), m.Version(), rr); err != nil {
		return errors.New("preview projection reconciliation failed")
	}
	err = waitPreview(ctx, func() (bool, error) {
		ack, found, err := rr.CurrentPreparationACK(ctx, previewTenant, previewWorker)
		if err != nil { return false, errors.New("preview ACK read failed") }
		if found && (ack.Generation != g || ack.SnapshotVersion != s.Version() || ack.RuntimeVersion != m.Version()) {
			return false, errors.New("preview ACK identity conflict")
		}
		return found, nil
	})
	if err != nil { return err }
	err = a.Activate(ctx, previewTenant, configsnapshot.RuntimeActivation{Generation:g, ExpectedEffectiveGeneration:0, OperationID:"preview-effective-v1", SnapshotVersion:s.Version(), RuntimeVersion:m.Version(), WorkerIDs:[]string{previewWorker}})
	if err != nil { return errors.New("preview activation failed") }
	if err := demo.ProjectEffectiveSourceEpoch(ctx, previewTenant, g, 0, rr, projector); err != nil { return errors.New("preview source epoch projection failed") }
	return nil
}

func waitPreview(ctx context.Context, read func() (bool, error)) error {
	ticker := time.NewTicker(200 * time.Millisecond)
	defer ticker.Stop()
	for {
		if err := ctx.Err(); err != nil { return err }
		found, err := read()
		if err != nil { return err }
		if found { return ctx.Err() }
		select {
		case <-ctx.Done(): return ctx.Err()
		case <-ticker.C:
		}
	}
}

// effectivePreviewRuntime has no write capability for publishing, installing
// or activating configuration. The manifest is restored from PostgreSQL;
// command-line flags and environment cannot override its routing/settings.
func effectivePreviewRuntime(parent context.Context) (http.Handler, func(), error) {
	ctx, cancel := context.WithTimeout(parent, previewSetupTimeout)
	defer cancel()
	secret, err := hex.DecodeString(os.Getenv("ADTECH_DEMO_HMAC_HEX"))
	if err != nil || len(secret) != 32 { return nil,nil,errors.New("invalid preview credential material") }
	p, closePools, err := capabilityPools("ADTECH_PREVIEW_", "READER","RUNTIME_READER","ACK","VERIFIER","HISTORY","TRADER","DELIVERY","BILLING")
	if err != nil { return nil,nil,err }
	fail := func(err error)(http.Handler,func(),error){ closePools(); return nil,nil,err }
	r, _ := configsnapshot.NewRegistryReader(p["READER"])
	rr, _ := configsnapshot.NewRuntimeRegistryReader(p["RUNTIME_READER"])
	ack, _ := configsnapshot.NewRuntimePreparationAcker(p["ACK"])
	v, _ := configsnapshot.NewPolicyVerifier(p["VERIFIER"])
	history, _ := decision.NewHistoricalReader(p["HISTORY"])
	err = waitPreview(ctx,func()(bool,error){
		c,found,err := r.CurrentProjectionConfirmation(ctx,previewTenant)
		if err != nil { return false,errors.New("preview confirmation unavailable") }
		if found && c.Generation != previewGeneration { return false,errors.New("preview generation conflict") }
		return found,nil
	})
	if err != nil { return fail(err) }
	expected := demo.CredentialReference{Tenant:previewTenant,KeyID:"producer",Revision:previewRevision}
	prepared, err := demo.PrepareConfirmedPolicyRuntime(ctx,previewTenant,previewGeneration,rr,r,v,func(_ context.Context,ref demo.CredentialReference)(demo.CredentialMaterial,error){
		if ref != expected { return demo.CredentialMaterial{},errors.New("unsupported preview credential revision") }
		return demo.CredentialMaterial{Reference:expected,Secret:secret},nil
	})
	if err != nil { return fail(errors.New("preview runtime preparation failed")) }
	h, err := prepared.BuildFencedServingHandler(ctx,previewWorker,rr,ack,history,p["TRADER"],p["DELIVERY"],p["BILLING"])
	if err != nil { return fail(errors.New("preview serving assembly failed")) }
	return h,closePools,nil
}
