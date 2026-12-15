package gateway

import (
	"testing"
	"time"
)

func TestRetryAfterSecondsRoundsUpAndEnforcesMinimum(t *testing.T) {
	tests := []struct {
		name  string
		delay time.Duration
		want  int
	}{
		{name: "negative delay", delay: -time.Second, want: 1},
		{name: "zero delay", delay: 0, want: 1},
		{name: "fraction rounds up", delay: 1100 * time.Millisecond, want: 2},
		{name: "whole seconds stay unchanged", delay: 2 * time.Second, want: 2},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := retryAfterSeconds(tt.delay); got != tt.want {
				t.Fatalf("retryAfterSeconds(%s) = %d, want %d", tt.delay, got, tt.want)
			}
		})
	}
}
