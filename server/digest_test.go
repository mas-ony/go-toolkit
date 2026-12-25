package server

// Tests for digest.go.
//
// What DigestAuth promises: a request without a login gets a challenge and
// no log line, an answered challenge reaches the route, and a wrong login
// is refused with a log line that names neither the header nor the
// password.

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gofiber/fiber/v3"
	"github.com/gofiber/fiber/v3/middleware/requestid"
	"github.com/mas-ony/go-toolkit/digest"
	"github.com/mas-ony/go-toolkit/internal/testutil"
	"github.com/rs/zerolog"
)

// newDigestApp returns an app whose POST /events is guarded by DigestAuth
// for hikpush, logging into w.
func newDigestApp(t *testing.T, w io.Writer) *fiber.App {
	t.Helper()
	v, err := digest.NewVerifier("events", "hikpush", "s3cret-pw")
	if err != nil {
		t.Fatal(err)
	}
	log := zerolog.New(w)
	app := fiber.New(fiber.Config{
		ErrorHandler: ErrorHandler(log, "request_id"),
	})
	app.Use(requestid.New())
	app.Post("/events", DigestAuth(log, "request_id", v),
		func(c fiber.Ctx) error { return c.SendString("in") })
	return app
}

// post sends POST /events with an Authorization header, none when auth is
// empty.
func post(t *testing.T, app *fiber.App, auth string) *http.Response {
	t.Helper()
	req := httptest.NewRequest(fiber.MethodPost, "/events",
		strings.NewReader(`{"event":1}`))
	if auth != "" {
		req.Header.Set(fiber.HeaderAuthorization, auth)
	}
	resp, err := app.Test(req)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = resp.Body.Close() })
	return resp
}

// answer logs in to the challenge resp carries.
func answer(t *testing.T, resp *http.Response, password string) string {
	t.Helper()
	ch, err := digest.ParseChallenge(
		resp.Header.Get(fiber.HeaderWWWAuthenticate))
	if err != nil {
		t.Fatalf("the 401 carries no usable challenge: %v", err)
	}
	auth, err := ch.Answer(fiber.MethodPost, "/events", "hikpush", password)
	if err != nil {
		t.Fatal(err)
	}
	return auth
}

func TestDigestAuthChallengesARequestWithoutALogin(t *testing.T) {
	t.Parallel()
	var logs bytes.Buffer
	resp := post(t, newDigestApp(t, &logs), "")
	if resp.StatusCode != fiber.StatusUnauthorized {
		t.Fatalf("status = %d, want 401", resp.StatusCode)
	}
	answer(t, resp, "s3cret-pw") // parses the challenge
	var env map[string]any
	if err := json.NewDecoder(resp.Body).Decode(&env); err != nil ||
		env["success"] != false {
		t.Errorf("body is not the failure envelope: %v %v", env, err)
	}
	if logs.Len() != 0 {
		t.Errorf("the opening request of an exchange was logged: %s", &logs)
	}
}

func TestDigestAuthLetsAnAnsweredChallengeThrough(t *testing.T) {
	t.Parallel()
	app := newDigestApp(t, io.Discard)
	resp := post(t, app, answer(t, post(t, app, ""), "s3cret-pw"))
	body, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != fiber.StatusOK || string(body) != "in" {
		t.Errorf("status %d, body %q: the route did not run",
			resp.StatusCode, body)
	}
}

func TestDigestAuthLogsAWrongLoginWithoutItsValue(t *testing.T) {
	t.Parallel()
	var logs bytes.Buffer
	app := newDigestApp(t, &logs)
	auth := answer(t, post(t, app, ""), "wrong-pw")
	if resp := post(t, app, auth); resp.StatusCode != fiber.StatusUnauthorized {
		t.Fatalf("status = %d, want 401", resp.StatusCode)
	}
	line := testutil.Only(t, "log line", testutil.LogLines(t, logs.Bytes()))
	if line["handler"] != "digest" || line["method"] != "POST" ||
		line["path"] != "/events" || line["request_id"] == "" ||
		!strings.Contains(line["error"].(string), "password does not match") {
		t.Errorf("log line %v", line)
	}
	for _, secret := range []string{"wrong-pw", "s3cret-pw", "response="} {
		if strings.Contains(logs.String(), secret) {
			t.Errorf("the log carries %q: %s", secret, &logs)
		}
	}
}

func TestDigestAuthNeedsAVerifier(t *testing.T) {
	t.Parallel()
	testutil.MustPanic(t, "DigestAuth with a nil Verifier", func() {
		DigestAuth(zerolog.Nop(), "request_id", nil)
	})
}
