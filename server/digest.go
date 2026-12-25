package server

import (
	"errors"

	"github.com/gofiber/fiber/v3"
	"github.com/mas-ony/go-toolkit/digest"
	"github.com/mas-ony/go-toolkit/internal/logfield"
	"github.com/rs/zerolog"
)

// DigestAuth lets a request through only with a digest login v accepts,
// and answers any other with 401 and a fresh challenge. It goes on the
// routes it guards:
//
//	v, err := digest.NewVerifier("events", user, password)
//	...
//	app.Post("/events", server.DigestAuth(log, field, v), receive)
//
// A request with no Authorization header at all is how a digest exchange
// begins, the client learning its nonce from the 401, so that refusal is
// not logged; nor is a right answer to an expired nonce, which the client
// answers again by itself once the challenge says stale=true. Every other
// refusal is logged at warn with digest's reason, the request id under
// requestIDField, the method and the path, and never the header's value.
// A client with a wrong password keeps trying (a Hikvision terminal
// resends its event about once a second), and these lines are how an
// operator learns why nothing arrives.
//
// The 401 is returned as fiber.ErrUnauthorized, so ErrorHandler renders
// it in the envelope like any other refusal. The challenge header is set
// before that and survives it.
//
// v is required: a route mounted with a nil Verifier would refuse every
// request or none, depending on how the nil was read, so it panics here,
// at startup, as Deadline does for a duration that is not positive.
func DigestAuth(
	log zerolog.Logger,
	requestIDField string,
	v *digest.Verifier,
) fiber.Handler {
	if v == nil {
		panic("server: DigestAuth needs a digest.Verifier")
	}
	l := logfield.Handler(log, "digest")
	return func(c fiber.Ctx) error {
		header := c.Get(fiber.HeaderAuthorization)
		err := v.Check(c.Method(), c.OriginalURL(), header)
		if err == nil {
			return c.Next()
		}
		stale := errors.Is(err, digest.ErrStale)
		if header != "" && !stale {
			requestFields(l.Warn().Err(err), c, requestIDField).
				Msg("login refused")
		}
		c.Set(fiber.HeaderWWWAuthenticate, v.Challenge(stale))
		return fiber.ErrUnauthorized
	}
}
