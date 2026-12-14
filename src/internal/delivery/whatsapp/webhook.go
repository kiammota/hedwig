package whatsapp

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"strings"

	"codegen/internal/core"
)

const MaxWebhookBodyBytes = 3 * 1024 * 1024 // 3 MiB

// VerifySignature verifies X-Hub-Signature-256 against the raw request body in constant time.
func VerifySignature(appSecret string, body []byte, header string) bool {
	if appSecret == "" {
		return false
	}
	const prefix = "sha256="
	if !strings.HasPrefix(header, prefix) {
		return false
	}
	sigHex := strings.TrimPrefix(header, prefix)
	sigBytes, err := hex.DecodeString(sigHex)
	if err != nil || len(sigBytes) != sha256.Size {
		return false
	}
	mac := hmac.New(sha256.New, []byte(appSecret))
	mac.Write(body)
	expected := mac.Sum(nil)
	return hmac.Equal(sigBytes, expected)
}

type webhookEnvelope struct {
	Object string `json:"object"`
	Entry  []struct {
		Changes []struct {
			Field string `json:"field"`
			Value struct {
				Statuses []struct {
					ID     string `json:"id"`
					Status string `json:"status"`
					Errors []struct {
						Code int `json:"code"`
					} `json:"errors"`
				} `json:"statuses"`
				Messages []struct {
					Type    string `json:"type"`
					Context struct {
						ID string `json:"id"`
					} `json:"context"`
					Button struct {
						Payload string `json:"payload"`
					} `json:"button"`
				} `json:"messages"`
			} `json:"value"`
		} `json:"changes"`
	} `json:"entry"`
}

// StatusEvent represents a parsed status update from a Meta webhook.
type StatusEvent struct {
	ProviderMessageID string
	Status            core.DeliveryStatus
	ErrorCode         *int
}

// ButtonEvent represents a parsed button click (e.g. DID_NOT_REQUEST_CODE) from a Meta webhook.
type ButtonEvent struct {
	ContextMessageID string
	Payload          string
}

// WebhookBatch holds all parsed events from a single Meta webhook POST.
type WebhookBatch struct {
	IgnoredObject bool
	Statuses      []StatusEvent
	Buttons       []ButtonEvent
	IgnoredCount  int
}

// ParseWebhook leniently decodes a Meta webhook payload.
func ParseWebhook(raw []byte) (WebhookBatch, error) {
	var env webhookEnvelope
	if err := json.Unmarshal(raw, &env); err != nil {
		return WebhookBatch{}, err
	}
	if env.Object != "whatsapp_business_account" {
		return WebhookBatch{IgnoredObject: true}, nil
	}

	var batch WebhookBatch
	for _, entry := range env.Entry {
		for _, ch := range entry.Changes {
			for _, st := range ch.Value.Statuses {
				var status core.DeliveryStatus
				switch st.Status {
				case "sent":
					status = core.StatusSent
				case "delivered":
					status = core.StatusDelivered
				case "read":
					status = core.StatusRead
				case "failed":
					status = core.StatusFailed
				default:
					batch.IgnoredCount++
					continue
				}
				var errCode *int
				if len(st.Errors) > 0 && st.Errors[0].Code != 0 {
					c := st.Errors[0].Code
					errCode = &c
				}
				batch.Statuses = append(batch.Statuses, StatusEvent{
					ProviderMessageID: st.ID,
					Status:            status,
					ErrorCode:         errCode,
				})
			}
			for _, msg := range ch.Value.Messages {
				if msg.Type == "button" && msg.Button.Payload == "DID_NOT_REQUEST_CODE" {
					batch.Buttons = append(batch.Buttons, ButtonEvent{
						ContextMessageID: msg.Context.ID,
						Payload:          msg.Button.Payload,
					})
				} else {
					batch.IgnoredCount++
				}
			}
		}
	}
	return batch, nil
}
