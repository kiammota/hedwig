package evolution

import (
	"crypto/subtle"
	"encoding/json"
	"strings"

	"codegen/internal/core"
)

const MaxWebhookBodyBytes = 2 * 1024 * 1024 // 2 MiB

// VerifySecret compares the configured Evolution webhook secret with the incoming header in constant time.
func VerifySecret(secret, header string) bool {
	if secret == "" || header == "" {
		return false
	}
	return subtle.ConstantTimeCompare([]byte(secret), []byte(header)) == 1
}

type webhookEnvelope struct {
	Event    string          `json:"event"`
	Instance string          `json:"instance"`
	Data     json.RawMessage `json:"data"`
	APIKey   string          `json:"apikey"` // parsed only to ensure it is never logged or stored
}

type messageUpdateItem struct {
	KeyID  string `json:"keyId"`
	Status string `json:"status"`
	Key    struct {
		ID string `json:"id"`
	} `json:"key"`
}

type connectionUpdateData struct {
	State string `json:"state"`
}

// StatusEvent represents a parsed Evolution messages.update delivery status event.
type StatusEvent struct {
	ProviderMessageID string
	Status            core.DeliveryStatus
}

// WebhookBatch holds parsed events from a single Evolution webhook POST.
type WebhookBatch struct {
	IgnoredInstance bool
	IgnoredEvent    bool
	Statuses        []StatusEvent
	ConnectionState string
	IgnoredCount    int
}

// NormalizeEvent normalizes Evolution event names (e.g. MESSAGES_UPDATE -> messages.update).
func NormalizeEvent(event string) string {
	return strings.ReplaceAll(strings.ToLower(strings.TrimSpace(event)), "_", ".")
}

// ParseWebhook parses an Evolution API v2 webhook payload.
func ParseWebhook(raw []byte, expectedInstance string) (WebhookBatch, error) {
	var env webhookEnvelope
	if err := json.Unmarshal(raw, &env); err != nil {
		return WebhookBatch{}, err
	}
	if expectedInstance != "" && env.Instance != "" && !strings.EqualFold(env.Instance, expectedInstance) {
		return WebhookBatch{IgnoredInstance: true}, nil
	}

	var batch WebhookBatch
	switch NormalizeEvent(env.Event) {
	case "messages.update":
		items := parseMessageUpdateItems(env.Data)
		if len(items) == 0 {
			batch.IgnoredCount++
			return batch, nil
		}
		for _, item := range items {
			msgID := strings.TrimSpace(item.KeyID)
			if msgID == "" {
				msgID = strings.TrimSpace(item.Key.ID)
			}
			status, ok := mapEvolutionStatus(item.Status)
			if !ok || msgID == "" {
				batch.IgnoredCount++
				continue
			}
			batch.Statuses = append(batch.Statuses, StatusEvent{
				ProviderMessageID: msgID,
				Status:            status,
			})
		}
	case "connection.update":
		var cu connectionUpdateData
		if err := json.Unmarshal(env.Data, &cu); err != nil || strings.TrimSpace(cu.State) == "" {
			batch.IgnoredCount++
			return batch, nil
		}
		batch.ConnectionState = strings.ToLower(strings.TrimSpace(cu.State))
	default:
		batch.IgnoredEvent = true
	}
	return batch, nil
}

func parseMessageUpdateItems(raw json.RawMessage) []messageUpdateItem {
	if len(raw) == 0 {
		return nil
	}
	var single messageUpdateItem
	if err := json.Unmarshal(raw, &single); err == nil && (single.KeyID != "" || single.Key.ID != "" || single.Status != "") {
		return []messageUpdateItem{single}
	}
	var list []messageUpdateItem
	if err := json.Unmarshal(raw, &list); err == nil {
		return list
	}
	return nil
}

func mapEvolutionStatus(raw string) (core.DeliveryStatus, bool) {
	switch strings.ToUpper(strings.TrimSpace(raw)) {
	case "PENDING":
		return core.StatusAccepted, true
	case "SERVER_ACK":
		return core.StatusSent, true
	case "DELIVERY_ACK":
		return core.StatusDelivered, true
	case "READ", "PLAYED":
		return core.StatusRead, true
	case "ERROR":
		return core.StatusFailed, true
	default:
		return "", false
	}
}
