//go:build adtech_legacy_test

package main

import (
	"context"
	"encoding/hex"
	"errors"
	"net/http"
	"os"
	"time"

	"github.com/avaargsh/adtech-platform/internal/demo"
)

// Only the preceding-schema process regression build exposes this mode.
const legacyPolicyEnabled = true

func legacyPolicyRuntime(ctx context.Context, endpoint, currency string, admission, fanout int, timeout time.Duration) (http.Handler, func(), error) {
	secret, err := hex.DecodeString(os.Getenv("ADTECH_DEMO_HMAC_HEX"))
	if err != nil {
		return nil, nil, errors.New("invalid policy demo HMAC secret encoding")
	}
	c := demo.PolicyConfig{Endpoint: endpoint, Currency: currency, Admission: admission, Fanout: fanout, DemandTimeout: timeout, DBTimeout: time.Second,
		Tenant: os.Getenv("ADTECH_DEMO_TENANT"), Campaign: os.Getenv("ADTECH_DEMO_CAMPAIGN"), Contract: os.Getenv("ADTECH_DEMO_CONTRACT"), Version: os.Getenv("ADTECH_DEMO_CONFIG"), Creative: os.Getenv("ADTECH_DEMO_CREATIVE"), KeyID: os.Getenv("ADTECH_DEMO_KEY_ID"), Secret: secret}
	pools, closePools, err := capabilityPools("ADTECH_DEMO_", "TRADER", "DELIVERY", "BILLING")
	if err != nil {
		return nil, nil, err
	}
	h, err := demo.PolicyTrading(ctx, c, pools["TRADER"], pools["DELIVERY"], pools["BILLING"])
	if err != nil {
		closePools()
		return nil, nil, err
	}
	return h, closePools, nil
}
