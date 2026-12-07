package main

import (
	"context"
	"errors"
	"testing"
)

func TestPreviewManifestDeterministic(t *testing.T) {
	s, m, err := previewManifest()
	if err != nil { t.Fatal(err) }
	s2, m2, err := previewManifest()
	if err != nil { t.Fatal(err) }
	if s.Version()!=s2.Version() || m.Version()!=m2.Version() { t.Fatal("preview manifest is not reproducible") }
	d, err := m.Draft(s, previewTenant, m.Version())
	if err != nil { t.Fatal(err) }
	if d.KeyID!="producer" || d.CredentialRevision!=previewRevision || d.Endpoint!="http://127.0.0.1:8081/bid" {
		t.Fatal("preview manifest identity mismatch")
	}
}

func TestPreviewPoolsRejectMissingAndDuplicate(t *testing.T) {
	t.Setenv("ADTECH_PREVIEW_A_DSN","")
	if p, close, err := capabilityPools("ADTECH_PREVIEW_","A"); p!=nil || close!=nil || err==nil { t.Fatal("missing DSN accepted") }
	dsn := "postgres://test:test@127.0.0.1:1/test?sslmode=disable"
	t.Setenv("ADTECH_PREVIEW_A_DSN",dsn)
	t.Setenv("ADTECH_PREVIEW_B_DSN",dsn)
	if p, close, err := capabilityPools("ADTECH_PREVIEW_","A","B"); p!=nil || close!=nil || err==nil { t.Fatal("duplicate capability DSN accepted") }
}

func TestWaitPreviewFailsClosed(t *testing.T) {
	ctx,cancel:=context.WithCancel(context.Background())
	cancel()
	if err := waitPreview(ctx,func()(bool,error){t.Fatal("read after cancellation");return true,nil}); !errors.Is(err,context.Canceled) {t.Fatal(err)}
	sentinel:=errors.New("authority withheld")
	if err := waitPreview(context.Background(),func()(bool,error){return false,sentinel}); !errors.Is(err,sentinel) {t.Fatal(err)}
	if err := waitPreview(context.Background(),func()(bool,error){return true,nil}); err!=nil {t.Fatal(err)}
}
