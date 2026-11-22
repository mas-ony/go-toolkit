package config

// Tests for fiber_requestid_config.go.
//
// What the section promises: the header is required and has to be a legal
// HTTP field name, and the log line reports the generator from the field
// rather than asserting the middleware's default.

import (
	"strings"
	"testing"

	"golang.org/x/net/http/httpguts"
)

// The messages print tokenSpecials and httpguts does the checking, so the
// two have to name the same bytes: every byte httpguts accepts in a name
// is a letter, a digit or in tokenSpecials, and it accepts every one of
// those. A non-ASCII rune is refused on its first byte, and an empty name,
// which fiber.request_methods relies on, is refused as well.
func TestTokenSpecialsIsWhatHTTPGutsAccepts(t *testing.T) {
	t.Parallel()
	for i := range 256 {
		c := byte(i)
		listed := 'a' <= c && c <= 'z' || 'A' <= c && c <= 'Z' ||
			'0' <= c && c <= '9' || strings.IndexByte(tokenSpecials, c) >= 0
		name := string([]byte{c})
		if got := httpguts.ValidHeaderFieldName(name); got != listed {
			t.Errorf("byte %#x: httpguts accepts it %t, the message lists "+
				"it %t", c, got, listed)
		}
	}
	if httpguts.ValidHeaderFieldName("") {
		t.Error(`httpguts accepts "" as a field name`)
	}
}

// The header name reaches the wire verbatim, so it has to be a legal HTTP
// field name: a space or a colon in it would split or end the header on
// every response.
func TestRequestIDValidate(t *testing.T) {
	t.Parallel()
	runRules(t, map[string]any{"fiber.requestid.header": "X-Request-ID"},
		asSection(NewRequestIDConfig), []ruleCase{
			{"no header", map[string]any{
				"fiber.requestid.header": nil}, "fiber.requestid.header"},
			{"a space in the name", map[string]any{
				"fiber.requestid.header": "X Request ID"},
				"fiber.requestid.header"},
			{"a colon in the name", map[string]any{
				"fiber.requestid.header": "X-Request:ID"},
				"fiber.requestid.header"},
			{"another legal name", map[string]any{
				"fiber.requestid.header": "X-Correlation-ID"}, ""},
		})
}

// The generator is reported from the field rather than asserted, so a
// custom one assigned to the embedded Config shows up as such.
func TestRequestIDStringDerivesTheGenerator(t *testing.T) {
	t.Parallel()
	c := NewRequestIDConfig(withKeys(map[string]any{
		"fiber.requestid.header": "X-Request-ID"}, nil))
	if got := c.String(); !strings.Contains(got,
		"Generator=utils.SecureToken (middleware default)") {
		t.Errorf("String = %q, want the default generator named", got)
	}
	c.Generator = func() string { return "fixed" }
	if got := c.String(); !strings.Contains(got, "Generator=custom") {
		t.Errorf("String = %q, want Generator=custom", got)
	}
}
