package config

// The fiber.otel.* section of config.yaml.
//
// Keys in this section, with their environment-variable spellings:
//
//	fiber.otel.public_endpoint
//		FIBER_OTEL_PUBLIC_ENDPOINT
//
// One key, and that is the whole section — NewOtelConfig below reads
// exactly that one. The environment spelling holds only for a Viper built
// by NewViper; see the package documentation.

import (
	"fmt"

	fiberotel "github.com/gofiber/contrib/v3/otel"
	"github.com/mas-ony/go-toolkit/internal/upstream"
	"github.com/spf13/viper"
)

// OtelConfig holds the settings of the OpenTelemetry middleware, which
// records a server span and the HTTP server metrics of every request and
// continues the trace its caller propagated. The middleware takes options
// rather than a Config, so Options turns this section into them:
// fiberotel.New(cfg.Otel.Options()...).
//
// Where spans and metrics go is code, not configuration. The middleware
// reports to the global tracer provider, meter provider and propagator,
// which the service sets up at startup, or to ones it passes as options
// of its own after these. Until it does, nothing is recorded, and until a
// propagator is set, the service never joins its callers' traces.
//
// It belongs in front of the stack the package documentation lays out,
// before zerolog; see there for why.
type OtelConfig struct {
	// PublicEndpoint starts a new trace for every request, linked to the
	// caller's rather than continuing it, so a client cannot choose the
	// trace a request joins or whether it is sampled. Set it for a
	// service that clients outside your own systems reach; false, which
	// an absent key reads as and the middleware defaults to, trusts the
	// trace a caller sends.
	PublicEndpoint bool
}

// NewOtelConfig reads OtelConfig fields from the provided Viper instance.
//
// Never returns an error, and leaves nothing to reject: an absent key
// reads as false, the middleware's own default.
//
// This function is the authoritative list of keys the fiber.otel.* section
// supports. A key present in config.yaml but missing here is dead weight —
// Viper never looks it up, so neither the file nor an environment variable
// can supply it.
//
// The middleware's other options are not keys: its providers and
// propagators are values only code holds, its formatters and attribute
// callbacks are functions, and the rest keep the middleware's defaults
// until a deployment needs one, when the service passes it itself.
func NewOtelConfig(v *viper.Viper) *OtelConfig {
	return &OtelConfig{
		PublicEndpoint: v.GetBool("fiber.otel.public_endpoint"),
	}
}

// Options returns the middleware options this section sets, for
// fiberotel.New; a service appends its own, such as its providers, after
// them. A nil receiver sets none.
func (c *OtelConfig) Options() []fiberotel.Option {
	if c == nil || !c.PublicEndpoint {
		return nil
	}
	return []fiberotel.Option{fiberotel.WithPublicEndpoint()}
}

// Validate reports a section that was never built. Its one key is a bool,
// which has no invalid value, so there is nothing else to check.
func (c *OtelConfig) Validate() error {
	if c == nil {
		return upstream.NotInitialised("fiber.otel")
	}
	return nil
}

// String returns a loggable representation of OtelConfig.
func (c *OtelConfig) String() string {
	if c == nil {
		return nilLabel("OtelConfig")
	}
	return fmt.Sprintf("PublicEndpoint=%t", c.PublicEndpoint)
}
