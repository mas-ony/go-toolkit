package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/gofiber/fiber/v3"
	"github.com/mas-ony/go-toolkit/config"
	"github.com/mas-ony/go-toolkit/httpclient"
)

// captchaTimeout is the longest HCaptcha waits for hCaptcha's answer, which
// takes well under a second. A variable only so that a test can shorten it.
var captchaTimeout = 10 * time.Second

// maxCaptchaToken is the longest token HCaptcha passes on to hCaptcha,
// which issues ones of a few KiB.
const maxCaptchaToken = 32 << 10

// HCaptcha lets a request through only when hCaptcha says that a person
// solved the captcha token it carries, in the hcaptcha_token field of its
// JSON body. It goes on the routes a bot should not reach:
//
//	app.Post("/register", server.HCaptcha(cfg.HCaptcha), register)
//
// A request without a token is answered 400, and one whose token hCaptcha
// turns down 403. Both are returned as a *fiber.Error, so ErrorHandler
// renders them in the envelope like any other refusal.
//
// A self-hosted Cap server (https://trycap.dev) stands in for hCaptcha when
// cfg.SiteVerifyURL names it, and what is said of hCaptcha here then holds
// for Cap.
//
// A check is given ten seconds, or what is left of the request's own
// context when that is less, so an hCaptcha that stops answering cannot
// hold the requests it is checking. A check that fails lets nobody through:
// its error is returned as it is, for ErrorHandler to log and answer 500.
// An answer that blames cfg and not the token is such a failure too.
//
// cfg has to pass Validate. A route mounted without a secret would turn
// every request away, so HCaptcha panics here, at startup, as DigestAuth
// does for a nil Verifier.
func HCaptcha(cfg *config.HCaptchaConfig) fiber.Handler {
	if err := cfg.Validate(); err != nil {
		panic("server: HCaptcha: " + err.Error())
	}
	verify := strings.TrimSpace(cfg.SiteVerifyURL)
	if verify == "" {
		verify = config.DefaultHCaptchaSiteVerifyURL
	}
	client, err := httpclient.New(&config.ClientConfig{BaseURL: verify},
		httpclient.Options{})
	if err != nil {
		panic("server: HCaptcha: " + err.Error())
	}

	return func(c fiber.Ctx) error {
		var body struct {
			Token string `json:"hcaptcha_token"`
		}
		err := json.Unmarshal(c.Body(), &body)
		if err != nil || strings.TrimSpace(body.Token) == "" ||
			len(body.Token) > maxCaptchaToken {
			return fiber.NewError(fiber.StatusBadRequest,
				"a valid hcaptcha_token is required")
		}

		ctx, cancel := context.WithTimeout(c.Context(), captchaTimeout)
		defer cancel()
		form := url.Values{
			"secret":   {strings.TrimSpace(cfg.SecretKey)},
			"response": {body.Token},
		}
		var answer struct {
			Success bool            `json:"success"`
			Codes   json.RawMessage `json:"error-codes"`
		}
		err = client.Do(ctx, fiber.MethodPost, verify,
			[]byte(form.Encode()), fiber.MIMEApplicationForm, &answer)
		if err != nil && !turnedDown(err) {
			return fmt.Errorf("checking the captcha token: %w", err)
		}
		if blamesConfig(string(answer.Codes)) {
			return fmt.Errorf("checking the captcha token: %s", answer.Codes)
		}
		if !answer.Success {
			return fiber.NewError(fiber.StatusForbidden,
				"unable to check that you are not a robot")
		}
		return c.Next()
	}
}

// turnedDown reports whether err is a server's answer that a token is no
// good. hCaptcha gives that answer with a 200, which is no error, and Cap
// with a 400, 403 or 404. The body has to say so too, because a proxy in
// between gives the same statuses for reasons of its own.
func turnedDown(err error) bool {
	e, ok := errors.AsType[*httpclient.Error](err)
	return ok && slices.Contains([]int{fiber.StatusBadRequest,
		fiber.StatusForbidden, fiber.StatusNotFound}, e.Status) &&
		strings.Contains(e.Msg, `"success":false`) && !blamesConfig(e.Msg)
}

// blamesConfig reports whether a refusal is about the secret, the site key
// or the address of the check, with which nobody gets through, rather than
// about a token. NOT_FOUND is what Cap calls a path it does not serve.
func blamesConfig(refusal string) bool {
	return strings.Contains(refusal, "secret") ||
		strings.Contains(refusal, "NOT_FOUND")
}
