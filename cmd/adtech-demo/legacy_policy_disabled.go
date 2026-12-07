//go:build !adtech_legacy_test

package main

import (
	"context"
	"errors"
	"net/http"
	"time"
)

const legacyPolicyEnabled = false

// The product build contains no preceding-schema serving implementation.
func legacyPolicyRuntime(context.Context, string, string, int, int, time.Duration) (http.Handler, func(), error) {
	return nil, nil, errors.New("legacy policy mode is unavailable")
}
