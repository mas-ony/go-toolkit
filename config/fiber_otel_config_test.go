package config

// Tests for fiber_otel_config.go.
//
// What the section promises: public_endpoint becomes the middleware's
// WithPublicEndpoint and an absent or false one adds no option, and the
// log line says which way it is set.

import (
	"fmt"
	"testing"
)

// Options holds one option exactly when public_endpoint is true, and
// String reports the setting; a nil section sets nothing.
func TestOtelOptions(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		keys map[string]any
		want int
	}{
		{nil, 0},
		{map[string]any{"fiber.otel.public_endpoint": false}, 0},
		{map[string]any{"fiber.otel.public_endpoint": true}, 1},
	} {
		cfg := NewOtelConfig(withKeys(c.keys, nil))
		if got := len(cfg.Options()); got != c.want {
			t.Errorf("%v: %d options, want %d", c.keys, got, c.want)
		}
		want := fmt.Sprintf("PublicEndpoint=%t", c.want == 1)
		if got := cfg.String(); got != want {
			t.Errorf("%v: String = %q, want %q", c.keys, got, want)
		}
	}
	if got := (*OtelConfig)(nil).Options(); got != nil {
		t.Errorf("a nil section sets %d options", len(got))
	}
}
