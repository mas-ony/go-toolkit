package config

// Tests for fiber_otel_config.go.
//
// What the section promises: public_endpoint is false until it is set, and
// the log line says which way it is.

import (
	"fmt"
	"testing"
)

// The section reads public_endpoint, and String reports what it read.
func TestOtelPublicEndpoint(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		keys map[string]any
		want bool
	}{
		{nil, false},
		{map[string]any{"fiber.otel.public_endpoint": false}, false},
		{map[string]any{"fiber.otel.public_endpoint": true}, true},
	} {
		cfg := NewOtelConfig(withKeys(c.keys, nil))
		if cfg.PublicEndpoint != c.want {
			t.Errorf("%v: PublicEndpoint = %t, want %t",
				c.keys, cfg.PublicEndpoint, c.want)
		}
		want := fmt.Sprintf("PublicEndpoint=%t", c.want)
		if got := cfg.String(); got != want {
			t.Errorf("%v: String = %q, want %q", c.keys, got, want)
		}
	}
}
