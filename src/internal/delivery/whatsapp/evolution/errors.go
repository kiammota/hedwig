package evolution

import (
	"bytes"
	"encoding/json"
	"errors"
	"net"
	"strings"
	"syscall"

	"codegen/internal/core"
)

func classifyTransportError(err error) *core.DeliveryError {
	if errors.Is(err, syscall.ECONNREFUSED) || strings.Contains(strings.ToLower(err.Error()), "connection refused") {
		return &core.DeliveryError{
			Kind:   core.ErrorKindConfig,
			Detail: "evolution server connection refused",
		}
	}
	var netErr net.Error
	if errors.As(err, &netErr) && netErr.Timeout() {
		return &core.DeliveryError{
			Kind:      core.ErrorKindTransient,
			Retryable: true,
			Detail:    "evolution request timed out",
		}
	}
	return &core.DeliveryError{
		Kind:      core.ErrorKindTransient,
		Retryable: true,
		Detail:    "evolution transport error",
	}
}

func classifyHTTPError(status int, body []byte) *core.DeliveryError {
	lower := strings.ToLower(string(body))

	switch {
	case status == 401 || status == 403:
		return &core.DeliveryError{
			Kind:         core.ErrorKindConfig,
			ProviderCode: status,
			Detail:       "evolution authentication failed; verify instance API key",
		}
	case status == 404:
		return &core.DeliveryError{
			Kind:         core.ErrorKindConfig,
			ProviderCode: status,
			Detail:       "evolution instance not found",
		}
	case status == 429:
		return &core.DeliveryError{
			Kind:         core.ErrorKindThrottled,
			Retryable:    true,
			ProviderCode: status,
			Detail:       "evolution rate limited request",
		}
	case status == 503 && (strings.Contains(lower, "unlicensed") || strings.Contains(lower, "not activated") || strings.Contains(lower, "license")):
		return &core.DeliveryError{
			Kind:         core.ErrorKindConfig,
			ProviderCode: status,
			Detail:       "evolution server requires license activation",
		}
	case status >= 500:
		return &core.DeliveryError{
			Kind:         core.ErrorKindTransient,
			Retryable:    true,
			ProviderCode: status,
			Detail:       "evolution server error",
		}
	case status == 400:
		if bodyIndicatesNotOnWhatsApp(body) {
			return &core.DeliveryError{
				Kind:         core.ErrorKindRecipient,
				ProviderCode: status,
				Detail:       "recipient is not on WhatsApp",
			}
		}
		if strings.Contains(lower, "not connected") || strings.Contains(lower, "disconnected") || strings.Contains(lower, "connection") {
			return &core.DeliveryError{
				Kind:         core.ErrorKindConfig,
				ProviderCode: status,
				Detail:       "evolution instance is disconnected",
			}
		}
		return &core.DeliveryError{
			Kind:         core.ErrorKindRejected,
			ProviderCode: status,
			Detail:       "evolution rejected request",
		}
	default:
		return &core.DeliveryError{
			Kind:         core.ErrorKindRejected,
			ProviderCode: status,
			Detail:       "evolution rejected request",
		}
	}
}

func bodyIndicatesNotOnWhatsApp(body []byte) bool {
	var v any
	if err := json.Unmarshal(bytes.TrimSpace(body), &v); err != nil {
		return false
	}
	return containsExistsFalse(v)
}

func containsExistsFalse(v any) bool {
	switch x := v.(type) {
	case map[string]any:
		if raw, ok := x["exists"]; ok {
			if b, isBool := raw.(bool); isBool && !b {
				return true
			}
		}
		for _, child := range x {
			if containsExistsFalse(child) {
				return true
			}
		}
	case []any:
		for _, item := range x {
			if containsExistsFalse(item) {
				return true
			}
		}
	}
	return false
}
