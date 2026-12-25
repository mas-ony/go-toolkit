package digest

// Tests for digest.go.
//
// What the package promises: a challenge parses as a real server sends it,
// an answer matches the RFCs' worked examples, a Verifier accepts its own
// challenge answered and refuses everything else, and a right answer to an
// expired nonce is told apart from a wrong one.

import (
	"crypto/md5" //nolint:gosec // the algorithm under test
	"errors"
	"strings"
	"testing"
	"time"
)

// terminalChallenge is what a Hikvision DS-K1T680DFW sends, verbatim,
// opaque="" and domain included.
const terminalChallenge = `Digest qop="auth", realm="DS-BB666150", ` +
	`nonce="ZGI5MzI5ZjMwZmJjMTY2YjYxYzE5YWRjNTg0N2IyOGQ=", ` +
	`stale="false", opaque="", domain="::"`

// mustParse parses a header as Answer and Check do, failing the test on an
// error.
func mustParse(t *testing.T, header string) map[string]string {
	t.Helper()
	p, err := parse(header)
	if err != nil {
		t.Fatalf("parse(%q): %v", header, err)
	}
	return p
}

func TestParseChallengeReadsTheTerminalsHeader(t *testing.T) {
	t.Parallel()
	c, err := ParseChallenge(terminalChallenge)
	if err != nil {
		t.Fatal(err)
	}
	if c.Realm != "DS-BB666150" ||
		c.Nonce != "ZGI5MzI5ZjMwZmJjMTY2YjYxYzE5YWRjNTg0N2IyOGQ=" ||
		c.Algorithm != "" || c.Stale || len(c.Qop) != 1 || c.Qop[0] != "auth" {
		t.Errorf("parsed %+v", c)
	}
	if !c.hasOpaque || c.Opaque != "" {
		t.Errorf("opaque: sent=%t value=%q, want sent and empty",
			c.hasOpaque, c.Opaque)
	}
}

func TestParseChallengeRefusals(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name, header string
		want         error
	}{
		{"no header", "", ErrNotDigest},
		{"basic", `Basic realm="x"`, ErrNotDigest},
		{"no nonce", `Digest realm="x", qop="auth"`, ErrMalformed},
		{"unclosed quote", `Digest realm="x, nonce="n`, ErrMalformed},
		{"named twice", `Digest nonce="a", nonce="b"`, ErrMalformed},
		{"no comma", `Digest realm="x" nonce="n"`, ErrMalformed},
		{"no value", `Digest realm`, ErrMalformed},
		{"SHA-1", `Digest nonce="n", algorithm=SHA-1`, ErrUnsupported},
		{"auth-int only", `Digest nonce="n", qop="auth-int"`, ErrUnsupported},
		{"sess without qop", `Digest nonce="n", algorithm=MD5-sess`,
			ErrUnsupported},
	} {
		if _, err := ParseChallenge(c.header); !errors.Is(err, c.want) {
			t.Errorf("%s: err = %v, want %v", c.name, err, c.want)
		}
	}
}

// The worked examples of RFC 2617 section 3.5 and RFC 7616 section 3.9.1,
// whose responses were computed independently of this package.
func TestAnswerMatchesTheRFCExamples(t *testing.T) {
	t.Parallel()
	const (
		nonce7616  = "7ypf/xlj9XXwfDPEoM4URrv/xwf94BcCAzFZH4GiTo0v"
		cnonce7616 = "f2/wE4q74E6zIJEtWaHKaf5wv/H5QzzpXusqGemxURZJ"
		opaque7616 = "FQhe/qaU925kfnzjCev0ciny7QMkPqMAFRtzCUYo5tdS"
	)
	for _, c := range []struct {
		name, challenge, password, cnonce, response string
	}{
		{"RFC 2617", `Digest realm="testrealm@host.com", ` +
			`qop="auth,auth-int", nonce="dcd98b7102dd2f0e8b11d0f600bfb0c093", ` +
			`opaque="5ccc069c403ebaf9f0171e9517f40e41"`,
			"Circle Of Life", "0a4f113b", "6629fae49393a05397450978507c4ef1"},
		{"RFC 7616 MD5", `Digest realm="http-auth@example.org", ` +
			`qop="auth, auth-int", algorithm=MD5, nonce="` + nonce7616 +
			`", opaque="` + opaque7616 + `"`,
			"Circle of Life", cnonce7616, "8ca523f5e9506fed4657c9700eebdbec"},
		{"RFC 7616 SHA-256", `Digest realm="http-auth@example.org", ` +
			`qop="auth, auth-int", algorithm=SHA-256, nonce="` + nonce7616 +
			`", opaque="` + opaque7616 + `"`, "Circle of Life", cnonce7616,
			"753927fa0e85d155564e2e272a28d1802ca10daf4496794697cf8db5856cb6c1"},
	} {
		ch, err := ParseChallenge(c.challenge)
		if err != nil {
			t.Fatalf("%s: %v", c.name, err)
		}
		auth, err := ch.answer("GET", "/dir/index.html", "Mufasa",
			c.password, c.cnonce)
		if err != nil {
			t.Fatalf("%s: %v", c.name, err)
		}
		p := mustParse(t, auth)
		if p["response"] != c.response {
			t.Errorf("%s: response = %s, want %s", c.name, p["response"],
				c.response)
		}
		if p["username"] != "Mufasa" || p["uri"] != "/dir/index.html" ||
			p["qop"] != "auth" || p["nc"] != nonceCount ||
			p["cnonce"] != c.cnonce || p["opaque"] != ch.Opaque ||
			p["algorithm"] != ch.Algorithm {
			t.Errorf("%s: answer %s", c.name, auth)
		}
	}
}

// The terminal sends opaque="" on every challenge, and an answer without
// it is not the answer the challenge asked for.
func TestAnswerEchoesOpaqueOnlyWhenSent(t *testing.T) {
	t.Parallel()
	for header, want := range map[string]bool{
		terminalChallenge:              true,
		`Digest nonce="n", qop="auth"`: false,
	} {
		ch, err := ParseChallenge(header)
		if err != nil {
			t.Fatal(err)
		}
		auth, err := ch.Answer("GET", "/", "u", "p")
		if err != nil {
			t.Fatal(err)
		}
		if got := strings.Contains(auth, `opaque=""`); got != want {
			t.Errorf("challenge %s: opaque echoed = %t, want %t",
				header, got, want)
		}
	}
}

// A challenge without qop gets RFC 2069's response, which has no nonce
// count and no client nonce in it.
func TestAnswerWithoutQop(t *testing.T) {
	t.Parallel()
	ch, err := ParseChallenge(`Digest realm="r", nonce="n"`)
	if err != nil {
		t.Fatal(err)
	}
	auth, err := ch.answer("GET", "/x", "u", "p", "c")
	if err != nil {
		t.Fatal(err)
	}
	p := mustParse(t, auth)
	want := sum(md5.New, sum(md5.New, "u", "r", "p"), "n",
		sum(md5.New, "GET", "/x"))
	if p["response"] != want || p["qop"] != "" || p["nc"] != "" ||
		p["cnonce"] != "" {
		t.Errorf("answer %s, want response %s and no qop", auth, want)
	}
}

// A -sess algorithm hashes the server and client nonces into HA1.
func TestAnswerSessHashesBothNoncesIn(t *testing.T) {
	t.Parallel()
	ch, err := ParseChallenge(`Digest realm="r", nonce="n", qop="auth", ` +
		`algorithm=MD5-sess`)
	if err != nil {
		t.Fatal(err)
	}
	auth, err := ch.answer("GET", "/x", "u", "p", "c")
	if err != nil {
		t.Fatal(err)
	}
	ha1 := sum(md5.New, sum(md5.New, "u", "r", "p"), "n", "c")
	want := sum(md5.New, ha1, "n", nonceCount, "c", "auth",
		sum(md5.New, "GET", "/x"))
	if p := mustParse(t, auth); p["response"] != want {
		t.Errorf("response = %s, want %s", p["response"], want)
	}
}

func TestAnswerRefusesALineBreak(t *testing.T) {
	t.Parallel()
	ch, err := ParseChallenge(terminalChallenge)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := ch.Answer("GET", "/", "u\r\nX-Evil: 1", "p"); err == nil {
		t.Error("a username with a line break was answered")
	}
}

// newVerifier returns a Verifier whose clock the test controls.
func newVerifier(t *testing.T, username string, now *time.Time) *Verifier {
	t.Helper()
	v, err := NewVerifier("events", username, "s3cret-pw")
	if err != nil {
		t.Fatal(err)
	}
	v.now = func() time.Time { return *now }
	return v
}

// login answers a fresh challenge from v as a client would.
func login(t *testing.T, v *Verifier, method, uri, username,
	password string) string {
	t.Helper()
	ch, err := ParseChallenge(v.Challenge(false))
	if err != nil {
		t.Fatal(err)
	}
	auth, err := ch.Answer(method, uri, username, password)
	if err != nil {
		t.Fatal(err)
	}
	return auth
}

func TestVerifierAcceptsItsOwnChallengeAnswered(t *testing.T) {
	t.Parallel()
	now := time.Now()
	// A quote in the username has to survive quoting on the way out and
	// unquoting on the way in.
	for _, user := range []string{"hikpush", `odd"name\`} {
		v := newVerifier(t, user, &now)
		auth := login(t, v, "POST", "/events?x=1", user, "s3cret-pw")
		if err := v.Check("POST", "/events?x=1", auth); err != nil {
			t.Errorf("user %q: %v", user, err)
		}
	}
}

// RFC 7616 lets a client name the target as an absolute URL.
func TestVerifierAcceptsAnAbsoluteURI(t *testing.T) {
	t.Parallel()
	now := time.Now()
	v := newVerifier(t, "hikpush", &now)
	auth := login(t, v, "POST", "https://10.0.0.5:8443/events", "hikpush",
		"s3cret-pw")
	if err := v.Check("POST", "/events", auth); err != nil {
		t.Error(err)
	}
}

// Each refusal is held to its reason as well. Any of these headers is
// refused by a later check once its own is gone, if only because the hash
// no longer matches, and the reason is what an operator reads in the log.
func TestVerifierRefusals(t *testing.T) {
	t.Parallel()
	now := time.Now()
	v := newVerifier(t, "hikpush", &now)
	other := newVerifier(t, "hikpush", &now)
	good := login(t, v, "POST", "/events", "hikpush", "s3cret-pw")
	// with is good with one part of it changed.
	with := func(old, changed string) string {
		if strings.Count(good, old) != 1 {
			t.Fatalf("%q is not in the answer once: %s", old, good)
		}
		return strings.Replace(good, old, changed, 1)
	}

	for _, c := range []struct{ name, method, target, header, why string }{
		{"no header", "POST", "/events", "", "not a Digest header"},
		{"basic", "POST", "/events", "Basic aGlrcHVzaDpzM2NyZXQtcHc=",
			"not a Digest header"},
		{"wrong password", "POST", "/events",
			login(t, v, "POST", "/events", "hikpush", "wrong-pw"),
			"the password does not match"},
		{"wrong username", "POST", "/events",
			login(t, v, "POST", "/events", "intruder", "s3cret-pw"),
			"unknown username"},
		{"another server's nonce", "POST", "/events",
			login(t, other, "POST", "/events", "hikpush", "s3cret-pw"),
			"not one this server issued"},
		{"answer for another path", "POST", "/admin", good,
			"not this request's target"},
		{"answer for another method", "PUT", "/events", good,
			"the password does not match"},
		{"tampered nonce", "POST", "/events", with(` nonce="`, ` nonce="A`),
			"not one this server issued"},
		{"another realm", "POST", "/events",
			with(`realm="events"`, `realm="admin"`), "another realm"},
		{"no qop", "POST", "/events", with("qop=auth, ", ""),
			"qop is not auth"},
		{"no nonce count", "POST", "/events", with(" nc=", " x="),
			"no nonce count or client nonce"},
		{"no client nonce", "POST", "/events", with(" cnonce=", " x="),
			"no nonce count or client nonce"},
		{"another algorithm", "POST", "/events",
			with("algorithm=MD5", "algorithm=SHA-256"),
			"an algorithm other than the MD5"},
	} {
		err := v.Check(c.method, c.target, c.header)
		if !errors.Is(err, ErrDenied) ||
			!strings.Contains(err.Error(), c.why) {
			t.Errorf("%s: err = %v, want ErrDenied for %q", c.name, err,
				c.why)
		}
		if err != nil && strings.Contains(err.Error(), "s3cret-pw") {
			t.Errorf("%s: the error names the password: %v", c.name, err)
		}
	}
}

// A right answer to an expired nonce is ErrStale, not ErrDenied, and the
// next challenge says stale=true so the client retries on its own.
func TestVerifierStaleNonce(t *testing.T) {
	t.Parallel()
	now := time.Now()
	v := newVerifier(t, "hikpush", &now)
	auth := login(t, v, "POST", "/events", "hikpush", "s3cret-pw")

	now = now.Add(NonceLifetime + time.Second)
	if err := v.Check("POST", "/events", auth); !errors.Is(err, ErrStale) {
		t.Fatalf("err = %v, want ErrStale", err)
	}
	ch, err := ParseChallenge(v.Challenge(true))
	if err != nil {
		t.Fatal(err)
	}
	if !ch.Stale {
		t.Error("the challenge after a stale nonce does not say stale=true")
	}
}

func TestNewVerifierRefusesMissingParts(t *testing.T) {
	t.Parallel()
	for _, c := range [][3]string{
		{"", "u", "p"}, {"r", "", "p"}, {"r", "u", ""}, {"r\n", "u", "p"},
	} {
		if _, err := NewVerifier(c[0], c[1], c[2]); err == nil {
			t.Errorf("NewVerifier%q accepted", c)
		}
	}
}
