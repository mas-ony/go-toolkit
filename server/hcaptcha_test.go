package server

// Tests for hcaptcha.go, against a server that stands in for hCaptcha and
// for Cap, which turns a token down with a status of its own.
//
// What HCaptcha promises: only a token hCaptcha accepts reaches the route,
// every refusal is answered in the envelope, and a check that gets no
// answer, or is refused for the service's own settings, lets nobody through
// and is logged.

import (
	"bytes"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gofiber/fiber/v3"
	"github.com/mas-ony/go-toolkit/config"
	"github.com/mas-ony/go-toolkit/internal/testutil"
	"github.com/rs/zerolog"
)

// newCaptchaApp returns an app whose POST /form runs under Deadline(d) and
// is guarded by HCaptcha, which asks siteverify, logging into w.
func newCaptchaApp(
	t *testing.T, w io.Writer, d time.Duration, siteverify http.HandlerFunc,
) *fiber.App {
	t.Helper()
	srv := httptest.NewServer(siteverify)
	t.Cleanup(srv.Close)
	app := fiber.New(fiber.Config{
		ErrorHandler: ErrorHandler(zerolog.New(w), "request_id"),
	})
	app.Post("/form", Deadline(d), HCaptcha(&config.HCaptchaConfig{
		SecretKey: "0xSecret", SiteVerifyURL: srv.URL + "/siteverify",
	}), func(c fiber.Ctx) error { return c.SendStatus(204) })
	return app
}

func TestHCaptcha(t *testing.T) {
	answers := map[string]struct {
		status int
		body   string
	}{
		"person":  {200, `{"success":true}`},
		"robot":   {200, `{"success":false,"error-codes":["bad-request"]}`},
		"garbled": {200, `<html>`},
		"wrong secret": {200, `{"success":false,` +
			`"error-codes":["invalid-input-secret"]}`},

		// Cap's own answers.
		"malformed": {400,
			`{"success":false,"error":"Missing required parameters"}`},
		"expired": {403, `{"success":false,"error":"Token expired"}`},
		"used":    {404, `{"success":false,"error":"Token not found"}`},
		"fault":   {500, `{"success":false,"error":"Internal error"}`},
		"wrong site key": {404,
			`{"success":false,"error":"Invalid site key or secret"}`},
		"wrong path": {404, `{"success":false,"error":"NOT_FOUND"}`},

		// A proxy in front of it, and a success its status contradicts.
		"blocked":   {403, `<html>403 Forbidden</html>`},
		"two minds": {403, `{"success":true}`},
	}
	var log bytes.Buffer
	app := newCaptchaApp(t, &log, time.Minute,
		func(w http.ResponseWriter, r *http.Request) {
			answer, ok := answers[r.PostFormValue("response")]
			if r.URL.Path != "/siteverify" || !ok ||
				r.PostFormValue("secret") != "0xSecret" {
				w.WriteHeader(http.StatusBadGateway)
				return
			}
			w.WriteHeader(answer.status)
			_, _ = io.WriteString(w, answer.body)
		})

	const (
		noToken   = "a valid hcaptcha_token is required"
		notPerson = "unable to check that you are not a robot"
		failed    = "internal server error"
	)
	for _, c := range []struct {
		body    string
		status  int
		message any
	}{
		{`{"hcaptcha_token":"person","name":"Ani"}`, 204, nil},
		{`{"hcaptcha_token":"robot"}`, 403, notPerson},
		{`{"hcaptcha_token":"malformed"}`, 403, notPerson},
		{`{"hcaptcha_token":"expired"}`, 403, notPerson},
		{`{"hcaptcha_token":"used"}`, 403, notPerson},
		{`{"hcaptcha_token":" "}`, 400, noToken},
		{`{"name":"Ani"}`, 400, noToken},
		{`hcaptcha_token=person`, 400, noToken},
		{`{"hcaptcha_token":"` + strings.Repeat("x", maxCaptchaToken+1) +
			`"}`, 400, noToken},
		{`{"hcaptcha_token":"garbled"}`, 500, failed},
		{`{"hcaptcha_token":"fault"}`, 500, failed},
		{`{"hcaptcha_token":"blocked"}`, 500, failed},
		{`{"hcaptcha_token":"two minds"}`, 500, failed},
		{`{"hcaptcha_token":"wrong secret"}`, 500, failed},
		{`{"hcaptcha_token":"wrong site key"}`, 500, failed},
		{`{"hcaptcha_token":"wrong path"}`, 500, failed},
		{`{"hcaptcha_token":"refused by status"}`, 500, failed},
	} {
		log.Reset()
		status, env := send(t, app, "POST", "/form", c.body)
		if status != c.status || env["message"] != c.message {
			t.Errorf("%.40s: got %d %v, want %d %v", c.body, status, env,
				c.status, c.message)
		}
		if logged := strings.Contains(log.String(),
			"checking the captcha token"); logged != (c.status == 500) {
			t.Errorf("%.40s: answered %d and logged %q", c.body, status,
				log.String())
		}
	}
}

// An hCaptcha that takes a check and never answers it holds the request no
// longer than the check's own limit, or the request's deadline when that
// comes first. Without either, every such request would wait for good.
func TestHCaptchaGivesUpOnAnAnswerThatNeverComes(t *testing.T) {
	for name, c := range map[string]struct{ limit, deadline time.Duration }{
		"the check's limit":      {50 * time.Millisecond, time.Minute},
		"the request's deadline": {time.Minute, 50 * time.Millisecond},
	} {
		t.Run(name, func(t *testing.T) {
			testutil.Set(t, &captchaTimeout, c.limit)
			var log bytes.Buffer
			app := newCaptchaApp(t, &log, c.deadline,
				func(_ http.ResponseWriter, r *http.Request) {
					_, _ = io.Copy(io.Discard, r.Body)
					<-r.Context().Done()
				})
			status, env := send(t, app, "POST", "/form",
				`{"hcaptcha_token":"person"}`)
			if status != 500 || env["message"] != "internal server error" {
				t.Errorf("got %d %v, want a 500", status, env)
			}
			if !strings.Contains(log.String(), "deadline exceeded") {
				t.Errorf("the log does not say why: %s", log.String())
			}
		})
	}
}

// A section that would turn every request away is refused at startup.
func TestHCaptchaRefusesASectionItCannotUse(t *testing.T) {
	testutil.MustPanic(t, "no section", func() { HCaptcha(nil) })
	testutil.MustPanic(t, "no secret",
		func() { HCaptcha(&config.HCaptchaConfig{}) })
}
