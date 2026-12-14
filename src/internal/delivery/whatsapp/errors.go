package whatsapp

import (
	"encoding/json"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"time"

	"codegen/internal/core"
)

// Meta Graph API error codes verified against:
// https://developers.facebook.com/documentation/business-messaging/whatsapp/support/error-codes (v27.0, Dec 2026)

type graphErrorEnvelope struct {
	Error *graphErrorDetail `json:"error"`
}

type graphErrorDetail struct {
	Message      string          `json:"message"`
	Type         string          `json:"type"`
	Code         int             `json:"code"`
	ErrorSubcode int             `json:"error_subcode"`
	FBTraceID    string          `json:"fbtrace_id"`
	ErrorData    *graphErrorData `json:"error_data"`
}

type graphErrorData struct {
	MessagingProduct string `json:"messaging_product"`
	Details          string `json:"details"`
}

type errorClassification struct {
	kind      core.DeliveryErrorKind
	retryable bool
}

var errorCodeTable = map[int]errorClassification{
	// Config / auth / permissions / template setup
	0:      {kind: core.ErrorKindConfig, retryable: false}, // Unable to authenticate app user
	3:      {kind: core.ErrorKindConfig, retryable: false}, // Capability or permissions issue
	10:     {kind: core.ErrorKindConfig, retryable: false}, // Permission not granted or removed
	100:    {kind: core.ErrorKindConfig, retryable: false}, // Invalid parameter
	104:    {kind: core.ErrorKindConfig, retryable: false}, // Access token required
	190:    {kind: core.ErrorKindConfig, retryable: false}, // Access token expired or invalid
	200:    {kind: core.ErrorKindConfig, retryable: false}, // Permissions error
	368:    {kind: core.ErrorKindConfig, retryable: false}, // Temporarily blocked for policy violations
	131009: {kind: core.ErrorKindConfig, retryable: false}, // Parameter value is not valid
	131031: {kind: core.ErrorKindConfig, retryable: false}, // Account locked / restricted
	131037: {kind: core.ErrorKindConfig, retryable: false}, // Display name not approved
	131042: {kind: core.ErrorKindConfig, retryable: false}, // Business eligibility payment issue
	131062: {kind: core.ErrorKindConfig, retryable: false}, // Authentication templates must be sent to phone number, not BSUID
	132000: {kind: core.ErrorKindConfig, retryable: false}, // Template param count mismatch
	132001: {kind: core.ErrorKindConfig, retryable: false}, // Template does not exist or wrong language
	132005: {kind: core.ErrorKindConfig, retryable: false}, // Template hydrated text too long
	132007: {kind: core.ErrorKindConfig, retryable: false}, // Template format character policy violated
	132012: {kind: core.ErrorKindConfig, retryable: false}, // Template parameter format mismatch
	132015: {kind: core.ErrorKindConfig, retryable: false}, // Template is paused
	132016: {kind: core.ErrorKindConfig, retryable: false}, // Template is disabled
	132068: {kind: core.ErrorKindConfig, retryable: false}, // Flow blocked
	133010: {kind: core.ErrorKindConfig, retryable: false}, // Phone number not registered

	// Recipient cannot receive this message
	131021: {kind: core.ErrorKindRecipient, retryable: false}, // Recipient cannot be sender
	131026: {kind: core.ErrorKindRecipient, retryable: false}, // Message undeliverable / not on WhatsApp
	131030: {kind: core.ErrorKindRecipient, retryable: false}, // Recipient phone number not in allowed list
	131047: {kind: core.ErrorKindRecipient, retryable: false}, // Re-engagement message required
	131049: {kind: core.ErrorKindRecipient, retryable: false}, // Meta chose not to deliver (healthy ecosystem)
	131051: {kind: core.ErrorKindRecipient, retryable: false}, // Unsupported message type
	131052: {kind: core.ErrorKindRecipient, retryable: false}, // Media download error
	131053: {kind: core.ErrorKindRecipient, retryable: false}, // Media upload error

	// Throttled by Meta
	4:      {kind: core.ErrorKindThrottled, retryable: true}, // API too many calls
	17:     {kind: core.ErrorKindThrottled, retryable: true}, // API user too many calls
	613:    {kind: core.ErrorKindThrottled, retryable: true}, // Calls to this API have exceeded rate limit
	130429: {kind: core.ErrorKindThrottled, retryable: true}, // Rate limit hit (throughput)
	131048: {kind: core.ErrorKindThrottled, retryable: true}, // Spam rate limit hit
	131056: {kind: core.ErrorKindThrottled, retryable: true}, // Pair rate limit hit
	131064: {kind: core.ErrorKindThrottled, retryable: true}, // Messaging limit reached
	80007:  {kind: core.ErrorKindThrottled, retryable: true}, // WABA rate limit

	// Transient Meta infrastructure issues
	1:      {kind: core.ErrorKindTransient, retryable: true}, // API unknown
	2:      {kind: core.ErrorKindTransient, retryable: true}, // API service temporarily unavailable
	131000: {kind: core.ErrorKindTransient, retryable: true}, // Something went wrong
	131016: {kind: core.ErrorKindTransient, retryable: true}, // Service unavailable
	133015: {kind: core.ErrorKindTransient, retryable: true}, // Wait before re-registering
}

// ClassifyGraphError maps an HTTP status, Retry-After header, and Graph API JSON body into *core.DeliveryError.
func ClassifyGraphError(statusCode int, retryAfterHeader string, body []byte) *core.DeliveryError {
	var env graphErrorEnvelope
	if err := json.Unmarshal(body, &env); err != nil || env.Error == nil {
		kind := core.ErrorKindRejected
		retryable := false
		if statusCode >= 500 {
			kind = core.ErrorKindTransient
			retryable = true
		} else if statusCode == http.StatusUnauthorized || statusCode == http.StatusForbidden {
			kind = core.ErrorKindConfig
		} else if statusCode == http.StatusTooManyRequests {
			kind = core.ErrorKindThrottled
			retryable = true
		}
		return &core.DeliveryError{
			Kind:       kind,
			Retryable:  retryable,
			Detail:     "unexpected Graph API error response",
			RetryAfter: parseRetryAfter(retryAfterHeader),
		}
	}

	ge := env.Error
	slog.Warn("whatsapp graph api error",
		"code", ge.Code,
		"subcode", ge.ErrorSubcode,
		"fbtrace_id", ge.FBTraceID,
		"http_status", statusCode,
	)

	detail := ge.Message
	if ge.ErrorData != nil && ge.ErrorData.Details != "" {
		detail = ge.ErrorData.Details
	}

	retryAfter := parseRetryAfter(retryAfterHeader)

	if cls, ok := errorCodeTable[ge.Code]; ok {
		return &core.DeliveryError{
			Kind:         cls.kind,
			Retryable:    cls.retryable,
			ProviderCode: ge.Code,
			Detail:       detail,
			RetryAfter:   retryAfter,
		}
	}

	// Permission errors in 200-299 range.
	if ge.Code >= 200 && ge.Code <= 299 {
		return &core.DeliveryError{
			Kind:         core.ErrorKindConfig,
			Retryable:    false,
			ProviderCode: ge.Code,
			Detail:       detail,
			RetryAfter:   retryAfter,
		}
	}

	if statusCode == http.StatusUnauthorized || statusCode == http.StatusForbidden {
		return &core.DeliveryError{
			Kind:         core.ErrorKindConfig,
			Retryable:    false,
			ProviderCode: ge.Code,
			Detail:       detail,
			RetryAfter:   retryAfter,
		}
	}
	if statusCode == http.StatusTooManyRequests {
		return &core.DeliveryError{
			Kind:         core.ErrorKindThrottled,
			Retryable:    true,
			ProviderCode: ge.Code,
			Detail:       detail,
			RetryAfter:   retryAfter,
		}
	}
	if statusCode >= 500 {
		return &core.DeliveryError{
			Kind:         core.ErrorKindTransient,
			Retryable:    true,
			ProviderCode: ge.Code,
			Detail:       detail,
			RetryAfter:   retryAfter,
		}
	}

	return &core.DeliveryError{
		Kind:         core.ErrorKindRejected,
		Retryable:    false,
		ProviderCode: ge.Code,
		Detail:       detail,
		RetryAfter:   retryAfter,
	}
}

func parseRetryAfter(raw string) time.Duration {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return 0
	}
	if secs, err := strconv.Atoi(raw); err == nil && secs > 0 {
		return time.Duration(secs) * time.Second
	}
	return 0
}
