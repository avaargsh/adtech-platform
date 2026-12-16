package gateway

import (
	"encoding/json"

	"github.com/avaargsh/adtech-platform/internal/wireidentity"
)

func validID(s string) bool { return wireidentity.Valid(s) }

func decodeIdentity(raw json.RawMessage) (string, bool) { return wireidentity.Decode(raw) }
