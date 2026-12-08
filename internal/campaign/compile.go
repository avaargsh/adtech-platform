// Package campaign is a bounded offline authoring adapter for the existing
// route/policy snapshot compiler. It does not own configuration or funds.
package campaign

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"

	"github.com/avaargsh/adtech-platform/internal/configsnapshot"
)

const MaxDraftBytes = 64 * 1024
const draftFormat = "adtech.campaign-draft/v1"

type draft struct {
	Format    string          `json:"format"`
	TenantID  string          `json:"tenant_id"`
	Campaigns []campaignDraft `json:"campaigns"`
}
type campaignDraft struct {
	CampaignID string       `json:"campaign_id"`
	Currency   string       `json:"currency"`
	Routes     []routeDraft `json:"routes"`
}
type routeDraft struct {
	BidderID        string `json:"bidder_id"`
	ContractVersion string `json:"contract_version"`
	PublisherID     string `json:"publisher_id"`
	CreativeID      string `json:"creative_id"`
	FeeBPS          *int   `json:"fee_bps"`
	TTLSeconds      *int   `json:"ttl_seconds"`
}

// The draft schema uses only ASCII lowercase snake_case field names. Unicode
// case folding (for example, long s) can alias an ASCII JSON struct field
// even when strings.ToLower would leave the spelling unchanged.
func canonicalDraftKey(key string) bool {
	if len(key) == 0 {
		return false
	}
	for i := 0; i < len(key); i++ {
		c := key[i]
		if (c < 'a' || c > 'z') && (c < '0' || c > '9') && c != '_' {
			return false
		}
	}
	return true
}

// inspectJSON rejects duplicate or aliased keys before the typed Go decoder
// can silently overwrite them. The schema is only five containers deep.
func inspectJSON(d *json.Decoder, depth int) error {
	if depth > 8 {
		return errors.New("campaign draft nesting exceeds limit")
	}
	tok, err := d.Token()
	if err != nil {
		return err
	}
	switch tok {
	case json.Delim('{'):
		seen := map[string]bool{}
		for d.More() {
			tok, err := d.Token()
			if err != nil {
				return err
			}
			key, ok := tok.(string)
			if !ok || !canonicalDraftKey(key) || seen[key] {
				return errors.New("duplicate or noncanonical campaign draft field")
			}
			seen[key] = true
			if err := inspectJSON(d, depth+1); err != nil {
				return err
			}
		}
		_, err := d.Token()
		return err
	case json.Delim('['):
		for d.More() {
			if err := inspectJSON(d, depth+1); err != nil {
				return err
			}
		}
		_, err := d.Token()
		return err
	default:
		return nil
	}
}

// CompileJSON accepts one bounded v1 campaign document and delegates all
// route/policy identity, currency and policy validation to configsnapshot.
// It returns the existing snapshot format (not a second registry format).
func CompileJSON(r io.Reader) (*configsnapshot.Snapshot, error) {
	if r == nil {
		return nil, errors.New("missing campaign draft")
	}
	raw, err := io.ReadAll(io.LimitReader(r, MaxDraftBytes+1))
	if err != nil {
		return nil, errors.New("cannot read campaign draft")
	}
	if len(raw) == 0 || len(raw) > MaxDraftBytes {
		return nil, errors.New("invalid campaign draft size")
	}
	check := json.NewDecoder(bytes.NewReader(raw))
	check.UseNumber()
	if err := inspectJSON(check, 0); err != nil {
		return nil, fmt.Errorf("invalid campaign draft: %w", err)
	}
	if _, err := check.Token(); err != io.EOF {
		return nil, errors.New("unexpected data after campaign draft")
	}

	var input draft
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&input); err != nil {
		return nil, fmt.Errorf("invalid campaign draft: %w", err)
	}
	if input.Format != draftFormat || len(input.Campaigns) == 0 || len(input.Campaigns) > configsnapshot.MaxRoutes {
		return nil, errors.New("invalid campaign draft format or campaign count")
	}

	flat := configsnapshot.Draft{TenantID: input.TenantID}
	seen := make(map[string]bool, len(input.Campaigns))
	for i, c := range input.Campaigns {
		if seen[c.CampaignID] || len(c.Routes) == 0 || len(flat.Routes)+len(c.Routes) > configsnapshot.MaxRoutes {
			return nil, fmt.Errorf("campaign %d: duplicate identity, empty routes or route count exceeded", i)
		}
		seen[c.CampaignID] = true
		for j, r := range c.Routes {
			if r.FeeBPS == nil || r.TTLSeconds == nil {
				return nil, fmt.Errorf("campaign %d route %d: fee and TTL required", i, j)
			}
			flat.Routes = append(flat.Routes, configsnapshot.Route{
				BidderID: r.BidderID, CampaignID: c.CampaignID, Currency: c.Currency,
				ContractVersion: r.ContractVersion, PublisherID: r.PublisherID, CreativeID: r.CreativeID,
				FeeBPS: *r.FeeBPS, TTLSeconds: *r.TTLSeconds,
			})
		}
	}
	return configsnapshot.Compile(flat)
}
