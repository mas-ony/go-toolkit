package httpclient

// Tests for the digest login and the raw body.
//
// What the client promises: a Digest 401 is answered once, at once, for
// any method, and the answer names the target the server received; a
// refused answer is not retried; a client without a username leaves the
// 401 alone; and a *[]byte receives the body undecoded.

import (
	"errors"
	"io"
	"net/http"
	"sync/atomic"
	"testing"

	"github.com/gofiber/fiber/v3"
	"github.com/mas-ony/go-toolkit/config"
	"github.com/mas-ony/go-toolkit/digest"
)

// digestServer answers every request without a login v accepts with 401
// and a challenge, and every other with the response writer's job, given
// the body it read. It counts the requests it sees.
func digestServer(
	t *testing.T, seen *atomic.Int32,
	ok func(w http.ResponseWriter, body []byte),
) http.Handler {
	t.Helper()
	v, err := digest.NewVerifier("ISAPI", "admin", "s3cret-pw")
	if err != nil {
		t.Fatal(err)
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seen.Add(1)
		body, _ := io.ReadAll(r.Body)
		if err := v.Check(r.Method, r.RequestURI,
			r.Header.Get("Authorization")); err != nil {
			w.Header().Set("WWW-Authenticate", v.Challenge(false))
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		ok(w, body)
	})
}

// A POST is answered too: the 401 came before the server acted on it, so
// the answer is the login, not a replay, and it carries the body again.
func TestDigestChallengeIsAnsweredOnceForAPost(t *testing.T) {
	t.Parallel()
	var seen atomic.Int32
	c := testClient(t, digestServer(t, &seen,
		func(w http.ResponseWriter, body []byte) {
			writeEnvelope(w, http.StatusOK, string(body), nil)
		}),
		config.ClientConfig{Username: "admin", Password: "s3cret-pw"},
		Options{})

	var env Envelope[any]
	err := c.Do(t.Context(), fiber.MethodPost, c.URL("/search", nil),
		[]byte(`{"q":1}`), fiber.MIMEApplicationJSON, &env)
	if err != nil {
		t.Fatal(err)
	}
	if env.Message != `{"q":1}` {
		t.Errorf("the logged-in request carried %q, want the body",
			env.Message)
	}
	if n := seen.Load(); n != 2 {
		t.Errorf("%d requests, want the challenged one and its answer", n)
	}
}

// A Hikvision photo path carries an @ and a query-free tail; the answer
// has to name the target exactly as the transport sent it, which the
// server hashes. The *[]byte receives the photo as it arrived.
func TestDigestAnswerNamesTheTargetSentAndARawBodyIsKept(t *testing.T) {
	t.Parallel()
	photo := []byte("\xff\xd8\xff\xe0 not really a JPEG \xff\xd9")
	var seen atomic.Int32
	c := testClient(t, digestServer(t, &seen,
		func(w http.ResponseWriter, _ []byte) {
			w.Header().Set("Content-Type", "image/jpeg")
			_, _ = w.Write(photo)
		}),
		config.ClientConfig{Username: "admin", Password: "s3cret-pw"},
		Options{})

	var got []byte
	err := c.Do(t.Context(), fiber.MethodGet,
		c.URL("/LOCALS/pic/enrlFace/0/0000000001.jpg@WEB000000000002",
			nil), nil, "", &got)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != string(photo) {
		t.Errorf("body = %q, want the bytes sent", got)
	}
}

// The transport rewrites some addresses on the way out, by rules that are
// not net/url's. A server hashes the target it received, so an answer that
// names any other is a right password refused.
func TestDigestAnswerNamesATargetTheTransportRewrites(t *testing.T) {
	t.Parallel()
	var seen atomic.Int32
	c := testClient(t, digestServer(t, &seen,
		func(w http.ResponseWriter, _ []byte) { w.WriteHeader(200) }),
		config.ClientConfig{Username: "admin", Password: "s3cret-pw"},
		Options{})

	for _, target := range []string{
		"", "/", "/a//b", "/a/./b/../c", "/a%2Fb", "/a%20b", "/a b", "/a+b",
		"/a;b,c", "/a'(b)!*", "/a:b@c", "/a[1]", "/é", "/a?", "/a?b=1 2",
		"/a?b=%2f%2F", "/a?b='é'", "/a?b=1#c",
	} {
		err := c.Do(t.Context(), fiber.MethodGet, c.URL("", nil)+target,
			nil, "", nil)
		if err != nil {
			t.Errorf("%q: %v", target, err)
		}
	}
}

// A refused answer is a wrong password, and repeating it would spend the
// login attempts a device counts before locking the account.
func TestRefusedDigestAnswerIsNotRetried(t *testing.T) {
	t.Parallel()
	var seen atomic.Int32
	c := testClient(t, digestServer(t, &seen,
		func(w http.ResponseWriter, _ []byte) { w.WriteHeader(200) }),
		config.ClientConfig{Username: "admin", Password: "wrong-pw",
			Retries: 3, NoRetryMethods: []string{}},
		Options{})

	err := c.Do(t.Context(), fiber.MethodGet, c.URL("/x", nil), nil, "", nil)
	var apiErr *Error
	if !errors.As(err, &apiErr) || apiErr.Status != http.StatusUnauthorized {
		t.Fatalf("err = %v, want an *Error with status 401", err)
	}
	if n := seen.Load(); n != 2 {
		t.Errorf("%d requests, want the challenged one and one answer", n)
	}
}

// A server may offer several challenges, and one the client cannot answer
// may come first. The next one it can is answered; when there is none, the
// error names the fault and no login is spent.
func TestDigestAnswersTheFirstChallengeItCan(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name     string
		second   string // offered after a challenge of an unknown algorithm
		want     error
		requests int32
	}{
		{"then one it can", `Digest realm="x", nonce="n"`, nil, 2},
		{"then none", `Basic realm="x"`, digest.ErrUnsupported, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			var seen atomic.Int32
			c := testClient(t, http.HandlerFunc(
				func(w http.ResponseWriter, r *http.Request) {
					seen.Add(1)
					if r.Header.Get("Authorization") != "" {
						return
					}
					w.Header().Add("WWW-Authenticate",
						`Digest realm="x", nonce="n", algorithm=SHA-1`)
					w.Header().Add("WWW-Authenticate", tc.second)
					w.WriteHeader(http.StatusUnauthorized)
				}),
				config.ClientConfig{Username: "admin", Password: "s3cret-pw"},
				Options{})

			err := c.Do(t.Context(), fiber.MethodGet, c.URL("/x", nil), nil,
				"", nil)
			if !errors.Is(err, tc.want) {
				t.Errorf("err = %v, want %v", err, tc.want)
			}
			if n := seen.Load(); n != tc.requests {
				t.Errorf("%d requests, want %d", n, tc.requests)
			}
		})
	}
}

func TestClientWithoutUsernameLeavesTheChallengeUnanswered(t *testing.T) {
	t.Parallel()
	var seen atomic.Int32
	c := testClient(t, digestServer(t, &seen,
		func(w http.ResponseWriter, _ []byte) { w.WriteHeader(200) }),
		config.ClientConfig{}, Options{})

	err := c.Do(t.Context(), fiber.MethodGet, c.URL("/x", nil), nil, "", nil)
	var apiErr *Error
	if !errors.As(err, &apiErr) || apiErr.Status != http.StatusUnauthorized {
		t.Fatalf("err = %v, want an *Error with status 401", err)
	}
	if n := seen.Load(); n != 1 {
		t.Errorf("%d requests, want one", n)
	}
}

// An empty 2xx body is an empty slice for a *[]byte, not the decode error
// it is for a struct.
func TestRawBodyMayBeEmpty(t *testing.T) {
	t.Parallel()
	c := testClient(t, http.HandlerFunc(func(w http.ResponseWriter,
		_ *http.Request) {
		w.WriteHeader(http.StatusOK)
	}), config.ClientConfig{}, Options{})

	got := []byte("stale")
	if err := c.Do(t.Context(), fiber.MethodGet, c.URL("/x", nil), nil,
		"", &got); err != nil {
		t.Fatal(err)
	}
	if len(got) != 0 {
		t.Errorf("body = %q, want empty", got)
	}
}

func TestNewRefusesATokenBesideADigestLogin(t *testing.T) {
	t.Parallel()
	_, err := New(&config.ClientConfig{BaseURL: "https://device.example",
		Token: "t", Username: "admin", Password: "pw"}, Options{})
	if err == nil {
		t.Fatal("a token and a digest login were both accepted")
	}
}
