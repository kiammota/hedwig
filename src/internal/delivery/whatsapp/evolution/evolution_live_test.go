//go:build live

package evolution_test

import (
	"context"
	"os"
	"testing"
	"time"

	"codegen/internal/delivery/whatsapp/evolution"
)

// Run with: go test -tags=live ./internal/delivery/whatsapp/evolution -run TestEvolutionLiveConnectionState
// Requires: HEDWIG_TEST_EVOLUTION_LIVE=1, HEDWIG_EVOLUTION_URL, HEDWIG_EVOLUTION_API_KEY, HEDWIG_EVOLUTION_INSTANCE.
func TestEvolutionLiveConnectionState(t *testing.T) {
	if os.Getenv("HEDWIG_TEST_EVOLUTION_LIVE") != "1" {
		t.Skip("HEDWIG_TEST_EVOLUTION_LIVE != 1")
	}
	sender, err := evolution.NewSender(&evolution.Config{
		URL:      os.Getenv("HEDWIG_EVOLUTION_URL"),
		APIKey:   os.Getenv("HEDWIG_EVOLUTION_API_KEY"),
		Instance: os.Getenv("HEDWIG_EVOLUTION_INSTANCE"),
		Timeout:  5 * time.Second,
	}, nil)
	if err != nil {
		t.Fatalf("NewSender: %v", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	state, err := sender.FetchConnectionState(ctx)
	if err != nil {
		t.Fatalf("FetchConnectionState: %v", err)
	}
	t.Logf("live connection state: %s", state)
}
