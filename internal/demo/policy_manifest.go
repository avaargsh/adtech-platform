package demo

import (
	"context"
	"database/sql"
	"errors"
	"net/http"

	"github.com/avaargsh/adtech-platform/internal/configsnapshot"
)

// CredentialReference is the exact immutable producer revision named by
// the trusted manifest. It does not contain credential values.
type CredentialReference struct {
	Tenant, KeyID, Revision string
}

// CredentialMaterial is supplied by a trusted resolver. Returning matching
// metadata is an assertion by that resolver, not proof of secret provenance.
type CredentialMaterial struct {
	Reference CredentialReference
	Secret    []byte
}

type CredentialResolver func(context.Context, CredentialReference) (CredentialMaterial, error)

// PreparedPolicyRuntime owns a complete synthetic PolicyConfig. It is not
// an activation receipt, readiness ACK, active-generation check or listener.
type PreparedPolicyRuntime struct {
	config PolicyConfig
	confirmedIdentity *configsnapshot.RuntimeACKTarget
}

// PreparePolicyRuntime derives all runtime settings from the exact verified
// manifest and its projection. No caller-supplied override of version, route,
// tuning settings or credential reference is accepted. Resolve only the
// named revision, after verifying the manifest and projection.
func PreparePolicyRuntime(ctx context.Context, tenant, runtimeVersion string, m *configsnapshot.RuntimeManifest, s *configsnapshot.Snapshot, resolve CredentialResolver) (*PreparedPolicyRuntime, error) {
	if resolve == nil {
		return nil, errors.New("missing credential resolver")
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	d, err := m.Draft(s, tenant, runtimeVersion)
	if err != nil {
		return nil, err
	}
	// Draft revalidates the exact canonical projection and single mock route.
	routes := s.Routes()
	if len(routes) != 1 || routes[0].BidderID != "mock" {
		return nil, errors.New("unsupported runtime route")
	}
	ref := CredentialReference{Tenant: tenant, KeyID: d.KeyID, Revision: d.CredentialRevision}
	material, err := resolve(ctx, ref)
	if err != nil {
		// External resolver errors may include sensitive provider details.
		return nil, errors.New("credential resolution failed")
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if material.Reference != ref || len(material.Secret) < 32 || len(material.Secret) > 128 {
		return nil, errors.New("credential revision or material mismatch")
	}
	route := routes[0]
	c := PolicyConfig{
		Endpoint: d.Endpoint, Tenant: tenant, Campaign: route.CampaignID,
		Contract: route.ContractVersion, Version: runtimeVersion, Currency: route.Currency,
		Creative: route.CreativeID, KeyID: ref.KeyID, Secret: append([]byte(nil), material.Secret...),
		Admission: d.Admission, Fanout: d.Fanout, DemandTimeout: d.DemandTimeout, DBTimeout: d.DBTimeout,
	}
	if err := c.validate(); err != nil {
		return nil, err
	}
	return &PreparedPolicyRuntime{config: c}, nil
}

// BuildHandler wires the existing synthetic runtime without accepting new
// settings. It only constructs a handler; no listener, ACK, current desired
// check or traffic cutover occurs. The lifecycle owner must gate serving.
func (p *PreparedPolicyRuntime) BuildHandler(ctx context.Context, trader, delivery, billing *sql.DB) (http.Handler, error) {
	if p == nil {
		return nil, errors.New("missing prepared policy runtime")
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return PolicyTrading(ctx, p.config, trader, delivery, billing)
}
