package digest

import (
	"crypto/hmac"
	"crypto/md5" //nolint:gosec // RFC 7616's default algorithm, and the one devices send
	"crypto/rand"
	"crypto/sha256"
	"crypto/sha512"
	"crypto/subtle"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"hash"
	"net/url"
	"slices"
	"strings"
	"time"
)

// Sentinel errors. Every error this package returns reaches one of them
// through errors.Is, and Check's refusals carry a reason after it that
// names no credential, so a server may log them.
var (
	// ErrNotDigest is a header that names another scheme, or none.
	ErrNotDigest = errors.New("not a Digest header")

	// ErrMalformed is a Digest header whose parameters do not parse, or a
	// challenge without the nonce every answer is built on.
	ErrMalformed = errors.New("malformed Digest header")

	// ErrUnsupported is a challenge Answer cannot meet: an algorithm other
	// than MD5, SHA-256 and SHA-512-256, with or without -sess, or a qop
	// list without "auth".
	ErrUnsupported = errors.New("unsupported Digest challenge")

	// ErrDenied is a login Check refuses, a missing one included.
	ErrDenied = errors.New("digest login refused")

	// ErrStale is a login that was right for a nonce that has since
	// expired. The server says so with stale=true in its next challenge,
	// and the client answers that one without asking anyone for a
	// password again.
	ErrStale = errors.New("digest nonce expired")
)

// NonceLifetime is how long a nonce a Verifier issued is accepted. A
// client answers a challenge within milliseconds, so the window is there
// for clock steps and slow links, not for reuse.
const NonceLifetime = 5 * time.Minute

// nonceCount is the nc of every answer: each challenge is answered once.
const nonceCount = "00000001"

// quoter escapes what a quoted-string cannot carry as itself.
var quoter = strings.NewReplacer(`\`, `\\`, `"`, `\"`)

// Challenge is a parsed WWW-Authenticate: Digest header.
type Challenge struct {
	Realm     string
	Nonce     string
	Opaque    string
	Algorithm string   // as sent; empty means MD5
	Qop       []string // the qop values offered, lower-cased
	Stale     bool

	// hasOpaque and hasQop tell a parameter sent empty from one not sent:
	// an empty opaque still has to be echoed, and a challenge without qop
	// is answered the RFC 2069 way.
	hasOpaque bool
	hasQop    bool
}

// ParseChallenge reads the value of a WWW-Authenticate header. A response
// that carries several of them is the caller's to search: pass each until
// one parses, since a challenge Answer cannot meet may come first.
func ParseChallenge(header string) (*Challenge, error) {
	p, err := parse(header)
	if err != nil {
		return nil, err
	}
	c := &Challenge{
		Realm:     p["realm"],
		Nonce:     p["nonce"],
		Opaque:    p["opaque"],
		Algorithm: p["algorithm"],
		Stale:     strings.EqualFold(p["stale"], "true"),
	}
	_, c.hasOpaque = p["opaque"]
	qop, hasQop := p["qop"]
	c.hasQop = hasQop
	for q := range strings.SplitSeq(qop, ",") {
		if q = strings.ToLower(strings.TrimSpace(q)); q != "" {
			c.Qop = append(c.Qop, q)
		}
	}

	if c.Nonce == "" {
		return nil, fmt.Errorf("%w: the challenge carries no nonce",
			ErrMalformed)
	}
	_, sess, err := algorithm(c.Algorithm)
	if err != nil {
		return nil, err
	}
	if c.hasQop && !slices.Contains(c.Qop, "auth") {
		return nil, fmt.Errorf("%w: qop %q offers no \"auth\"",
			ErrUnsupported, qop)
	}
	// A -sess hash takes the client nonce, which travels only with qop.
	if sess && !c.hasQop {
		return nil, fmt.Errorf("%w: %s without qop", ErrUnsupported,
			c.Algorithm)
	}
	return c, nil
}

// Answer returns the Authorization header value that answers the
// challenge for one request. uri is the request target exactly as it is
// sent, path and query, since the server hashes the one it received.
func (c *Challenge) Answer(method, uri, username, password string) (
	string, error) {
	return c.answer(method, uri, username, password, rand.Text())
}

// answer is Answer with the client nonce supplied, which is what lets the
// tests check it against the RFCs' worked examples.
func (c *Challenge) answer(method, uri, username, password, cnonce string) (
	string, error) {
	// A quoted-string escapes quotes and backslashes, but nothing makes a
	// line break safe in a header.
	if strings.ContainsAny(username+uri, "\r\n") {
		return "", errors.New("digest: a username or uri holding a line " +
			"break cannot travel in a header")
	}
	h, sess, err := algorithm(c.Algorithm)
	if err != nil {
		return "", err
	}
	ha1 := sum(h, username, c.Realm, password)
	if sess {
		ha1 = sum(h, ha1, c.Nonce, cnonce)
	}
	ha2 := sum(h, method, uri)

	var b strings.Builder
	fmt.Fprintf(&b, "Digest username=%s, realm=%s, nonce=%s, uri=%s",
		quote(username), quote(c.Realm), quote(c.Nonce), quote(uri))
	if c.hasQop {
		fmt.Fprintf(&b, ", qop=auth, nc=%s, cnonce=%s, response=%s",
			nonceCount, quote(cnonce),
			quote(sum(h, ha1, c.Nonce, nonceCount, cnonce, "auth", ha2)))
	} else {
		fmt.Fprintf(&b, ", response=%s", quote(sum(h, ha1, c.Nonce, ha2)))
	}
	if c.Algorithm != "" {
		fmt.Fprintf(&b, ", algorithm=%s", c.Algorithm)
	}
	if c.hasOpaque {
		fmt.Fprintf(&b, ", opaque=%s", quote(c.Opaque))
	}
	return b.String(), nil
}

// Verifier issues challenges for one realm and checks answers against one
// username and password. It is safe for concurrent use: nothing on it is
// written after NewVerifier returns.
type Verifier struct {
	realm    string
	username string
	ha1      string // MD5(username:realm:password); the password is not kept
	key      []byte // signs the nonces; drawn per Verifier, so per process
	now      func() time.Time
}

// NewVerifier returns a Verifier for one account. Each argument is
// required, and the realm and username travel in headers, so neither may
// hold a line break.
func NewVerifier(realm, username, password string) (*Verifier, error) {
	switch {
	case realm == "":
		return nil, errors.New("digest: a verifier needs a realm")
	case username == "":
		return nil, errors.New("digest: a verifier needs a username")
	case password == "":
		return nil, errors.New("digest: a verifier needs a password")
	case strings.ContainsAny(realm+username, "\r\n"):
		return nil, errors.New("digest: a realm or username holding a " +
			"line break cannot travel in a header")
	}
	key := make([]byte, 32)
	_, _ = rand.Read(key) // never fails: crypto/rand aborts the program instead
	return &Verifier{
		realm:    realm,
		username: username,
		ha1:      sum(md5.New, username, realm, password),
		key:      key,
		now:      time.Now,
	}, nil
}

// Challenge returns a WWW-Authenticate header value with a fresh nonce.
// stale says the client's answer was right but its nonce had expired, so
// it should answer this one without treating the refusal as a wrong
// password.
func (v *Verifier) Challenge(stale bool) string {
	s := fmt.Sprintf(`Digest realm=%s, qop="auth", algorithm=MD5, nonce=%s`,
		quote(v.realm), quote(v.nonce(v.now())))
	if stale {
		s += ", stale=true"
	}
	return s
}

// Check reports whether an Authorization header value logs in to the
// request with this method and target: path and query as received. It
// returns nil, ErrStale for a right answer to an expired nonce, or an
// error reaching ErrDenied, whose text after the sentinel says why
// without naming the credential.
func (v *Verifier) Check(method, target, header string) error {
	p, err := parse(header)
	if err != nil {
		return fmt.Errorf("%w: %w", ErrDenied, err)
	}
	issued, ok := v.issued(p["nonce"])
	switch {
	case !ok:
		return deny("the nonce is not one this server issued")
	case p["username"] != v.username:
		return deny("unknown username")
	case p["realm"] != v.realm:
		return deny("another realm")
	case !strings.EqualFold(p["qop"], "auth"):
		return deny("qop is not auth")
	case p["nc"] == "" || p["cnonce"] == "":
		return deny("no nonce count or client nonce")
	case p["algorithm"] != "" && !strings.EqualFold(p["algorithm"], "MD5"):
		return deny("an algorithm other than the MD5 challenged with")
	case !sameTarget(p["uri"], target):
		return deny("the uri is not this request's target")
	}

	want := sum(md5.New, v.ha1, p["nonce"], p["nc"], p["cnonce"], "auth",
		sum(md5.New, method, p["uri"]))
	got := strings.ToLower(p["response"])
	if subtle.ConstantTimeCompare([]byte(got), []byte(want)) != 1 {
		return deny("wrong response: the password does not match")
	}
	// Either direction, so a clock stepped back does not refuse every
	// nonce issued just before it.
	if age := v.now().Sub(issued); age > NonceLifetime || age < -NonceLifetime {
		return ErrStale
	}
	return nil
}

// nonce returns a nonce issued at t: the time in nanoseconds, then an
// HMAC of it, in unpadded base64url, which needs no escaping in a quoted
// string.
func (v *Verifier) nonce(t time.Time) string {
	stamp := binary.BigEndian.AppendUint64(nil, uint64(t.UnixNano()))
	return base64.RawURLEncoding.EncodeToString(append(stamp, v.sign(stamp)...))
}

// sign is the HMAC a nonce carries after its time, cut to 16 bytes.
func (v *Verifier) sign(stamp []byte) []byte {
	m := hmac.New(sha256.New, v.key)
	m.Write(stamp)
	return m.Sum(nil)[:16]
}

// issued returns when a nonce was issued, and false for one this Verifier
// did not issue.
func (v *Verifier) issued(nonce string) (time.Time, bool) {
	b, err := base64.RawURLEncoding.DecodeString(nonce)
	if err != nil || len(b) != 24 || !hmac.Equal(b[8:], v.sign(b[:8])) {
		return time.Time{}, false
	}
	return time.Unix(0, int64(binary.BigEndian.Uint64(b[:8]))), true
}

// deny returns ErrDenied with a reason.
func deny(why string) error { return fmt.Errorf("%w: %s", ErrDenied, why) }

// sameTarget reports whether the uri an answer names is the request
// target: the same text, or an absolute URL whose path and query are it.
func sameTarget(uri, target string) bool {
	if uri == "" {
		return false
	}
	if uri == target {
		return true
	}
	u, err := url.Parse(uri)
	return err == nil && u.IsAbs() && u.RequestURI() == target
}

// algorithm returns the hash an algorithm name stands for, and whether it
// is a -sess variant. An absent name is MD5.
func algorithm(name string) (func() hash.Hash, bool, error) {
	base, sess := strings.CutSuffix(strings.ToUpper(name), "-SESS")
	switch {
	case base == "MD5" || name == "":
		return md5.New, sess, nil
	case base == "SHA-256":
		return sha256.New, sess, nil
	case base == "SHA-512-256":
		return sha512.New512_256, sess, nil
	}
	return nil, false, fmt.Errorf("%w: algorithm %q", ErrUnsupported, name)
}

// sum hashes the parts joined by colons and returns lower-case hex, the
// form every digest value takes.
func sum(h func() hash.Hash, parts ...string) string {
	x := h()
	x.Write([]byte(strings.Join(parts, ":")))
	return hex.EncodeToString(x.Sum(nil))
}

// quote returns s as a quoted-string.
func quote(s string) string { return `"` + quoter.Replace(s) + `"` }

// parse returns the auth-params of a Digest header, names lower-cased and
// quoted values unescaped. A parameter named twice is malformed rather
// than resolved either way, since a server and a client that resolved it
// differently would be checking different values.
func parse(header string) (map[string]string, error) {
	header = strings.TrimSpace(header)
	scheme, rest := header, ""
	if i := strings.IndexAny(header, " \t"); i >= 0 {
		scheme, rest = header[:i], header[i+1:]
	}
	if !strings.EqualFold(scheme, "Digest") {
		return nil, ErrNotDigest
	}

	p := make(map[string]string)
	for s := rest; ; {
		s = strings.TrimLeft(s, " \t,")
		if s == "" {
			return p, nil
		}
		eq := strings.IndexByte(s, '=')
		if eq < 0 {
			return nil, fmt.Errorf("%w: a parameter has no value",
				ErrMalformed)
		}
		name := strings.ToLower(strings.TrimRight(s[:eq], " \t"))
		if name == "" || strings.ContainsAny(name, " \t,\"") {
			return nil, fmt.Errorf("%w: a parameter has no name",
				ErrMalformed)
		}
		s = strings.TrimLeft(s[eq+1:], " \t")

		var value string
		if strings.HasPrefix(s, `"`) {
			var b strings.Builder
			i := 1
			for ; i < len(s) && s[i] != '"'; i++ {
				if s[i] == '\\' && i+1 < len(s) {
					i++
				}
				b.WriteByte(s[i])
			}
			if i == len(s) {
				return nil, fmt.Errorf("%w: a quoted value is not closed",
					ErrMalformed)
			}
			value, s = b.String(), s[i+1:]
		} else {
			end := strings.IndexAny(s, ", \t")
			if end < 0 {
				end = len(s)
			}
			value, s = s[:end], s[end:]
		}
		if _, dup := p[name]; dup {
			return nil, fmt.Errorf("%w: %s is given twice", ErrMalformed,
				name)
		}
		p[name] = value

		s = strings.TrimLeft(s, " \t")
		if s != "" && s[0] != ',' {
			return nil, fmt.Errorf("%w: parameters are not separated by "+
				"commas", ErrMalformed)
		}
	}
}
