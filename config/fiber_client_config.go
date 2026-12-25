package config

// The fiber.client.* section of config.yaml.
//
// Keys in this section, with their environment-variable spellings:
//
//	fiber.client.base_url
//		FIBER_CLIENT_BASE_URL
//	fiber.client.token
//		FIBER_CLIENT_TOKEN
//	fiber.client.username
//		FIBER_CLIENT_USERNAME
//	fiber.client.password
//		FIBER_CLIENT_PASSWORD
//	fiber.client.retries
//		FIBER_CLIENT_RETRIES
//	fiber.client.no_retry_methods
//		FIBER_CLIENT_NO_RETRY_METHODS
//	fiber.client.insecure
//		FIBER_CLIENT_INSECURE
//
// Seven keys, and that is the whole section — NewClientConfig below reads
// exactly these. The environment spelling holds only for a Viper built by
// NewViper; see the package documentation.

import (
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/gofiber/fiber/v3"
	"github.com/mas-ony/go-toolkit/internal/upstream"
	"github.com/spf13/viper"
)

// ClientConfig carries the settings for an OUTBOUND HTTP client, built with
// httpclient.New.
//
// The section is OPTIONAL, and an empty BaseURL is the setting that says so:
// a deployment that serves and calls nothing leaves the whole section out.
// That is why Validate lets an absent base URL through. The refusal belongs
// where something definitely wants a client, and it is there: httpclient.New
// returns "base URL is required" for an empty one. What Validate does check
// is a base URL that IS stated, since a value that is not a usable URL says
// the deployment meant to call something and cannot.
type ClientConfig struct {
	// BaseURL is the service root: scheme, host, and optionally a path
	// prefix, e.g. "https://api.example.com" or
	// "https://api.example.com/api/v1". A trailing slash is tolerated, and so
	// is the "/api/v1" a URL pasted out of a browser carries, provided the
	// client is built with httpclient.Options.TrimPathSuffix set to it.
	//
	// Empty means no client is configured. See the type comment: it is a
	// legitimate setting for a deployment that only serves, which is why
	// Validate lets it through. httpclient.New refuses it, at the one point
	// where something is definitely trying to build a client.
	//
	// It must not carry userinfo ("https://user:pass@host"). A credential
	// goes in Token, or in Username and Password, and String logs this
	// value on every start, so Validate refuses a password here rather
	// than let it reach the log.
	BaseURL string

	// Token is the bearer credential, sent as "Authorization: Bearer
	// <token>" on every request. Blank in config.yaml and supplied as
	// FIBER_CLIENT_TOKEN, the same way the database pair is.
	//
	// Not required, and that is the difference from those two. A service that
	// authenticates by network position rather than by header is a real
	// deployment, so an absent token is a working configuration and cannot be
	// rejected here. The failure it leaves is a 401 from the far end, which
	// names itself.
	Token string

	// Username and Password are a login for a server that challenges with
	// HTTP Digest (RFC 7616) instead of taking a bearer token: an IP
	// camera, a door terminal, a recorder. httpclient answers a Digest 401
	// with them, once per call. The password itself never crosses the wire,
	// only hashes of it salted with the server's nonce, so an http://
	// base_url does not expose it the way it would expose a token.
	//
	// The password is supplied as FIBER_CLIENT_PASSWORD and left blank in
	// config.yaml, as the token is. The two are required together, and
	// neither goes with Token; Validate says why.
	Username string
	Password string

	// Retries is how many ADDITIONAL attempts a retryable failure gets. Zero
	// means one attempt and no retry, which is the value an absent key reads
	// as.
	//
	// What counts as retryable is the transport's decision, not this
	// package's, and the usual rule is two kinds of failure: a transport
	// error (connection refused, reset, timeout) and the statuses that mean
	// "try again later" — 429, 500, 502, 503, 504. Every other 4xx is a
	// deterministic answer about this request and gets one attempt however
	// high this is set.
	//
	// It buys time as well as attempts. Under httpclient's backoff — doubling
	// from 500ms, capped at 8s — 2 spends up to 1.5s before giving up and 5
	// spends up to 15.5s, with each further retry adding the cap to a call
	// that is already failing. That is per REQUEST, so a batch of them
	// multiplies it: the reason to keep this small is the unattended run that
	// takes an hour to report the outage it hit in the first minute.
	Retries int

	// NoRetryMethods are the methods that get exactly one attempt whatever
	// the failure, and this key has THREE settings rather than two.
	//
	// Absent, it is nil, and the transport is expected to substitute its own
	// default: DefaultNoRetryMethod, POST, alone. Stated, it is exactly what
	// is stated. And stated EMPTY — `no_retry_methods: []` — every method is
	// replayed, which is the opposite of the default and has to be asked
	// for. splitList preserves that distinction (nil for a key no source
	// supplies, non-nil for a stated empty list, as
	// TestSplitListKeepsAbsentAndEmptyApart pins), which is what makes the
	// third setting expressible at all. A transport that treats nil and
	// empty alike collapses two of the three back into one, and this is the
	// field to check when it does.
	//
	// From the ENVIRONMENT an empty value is not the empty list: Viper's
	// AllowEmptyEnv is off, so FIBER_CLIENT_NO_RETRY_METHODS= reads as unset
	// and lands on the default instead. A lone comma is the empty list:
	// FIBER_CLIENT_NO_RETRY_METHODS=, reaches splitList's comma path and comes
	// back stated but empty. TestClientALoneCommaReplaysEveryMethod pins it.
	//
	// POST is the usual default because replaying a create is only safe when
	// the server can recognise the duplicate. Where the request body carries
	// nothing unique, a replayed POST whose first attempt had in fact landed
	// writes a SECOND row, and no later response can tell the two cases
	// apart. Widen this only for endpoints that address a specific id or
	// carry a natural key the server rejects a second copy on.
	NoRetryMethods []string

	// Insecure disables TLS certificate verification for every request the
	// client makes. The real case is a private CA on an internal deployment;
	// anything reachable from outside should fix its certificate instead.
	//
	// Inert under an http:// base_url, which negotiates no TLS to skip the
	// checks of — so true there is not a setting that does nothing dangerous,
	// it is a setting that will do something the day the URL gains its "s"
	// and nobody revisits this line.
	Insecure bool
}

// DefaultNoRetryMethod is what an absent fiber.client.no_retry_methods
// stands for: the one method httpclient.New gives a single attempt when
// the key names none. String prints it for that case, so the startup line
// and the transport cannot disagree about which method it is.
const DefaultNoRetryMethod = fiber.MethodPost

// NewClientConfig reads ClientConfig fields from the provided Viper instance.
//
// Never returns an error: absent keys and uncastable values both come back as
// zero values, which Validate rejects afterwards.
//
// This function is the authoritative list of keys the fiber.client.* section
// supports. A key present in config.yaml but missing here is dead weight —
// Viper never looks it up, so neither the file nor an environment variable
// can supply it.
//
// # Three things a client needs that are not here
//
// None of them is absent because it does not matter; each is a shape no key
// in this section could carry, and each belongs to the application that
// builds the client.
//
// All three are carried by httpclient.Options instead, which httpclient.New
// takes alongside a *ClientConfig. That is also why this section has no
// WithLogger: a logger travels in that struct rather than being copied onto a
// foreign config type the way ZerologConfig copies one.
//
// A HEADER MAP is the one shape this file cannot express well. Viper
// flattens a mapping into LEAF keys, so "fiber.client.headers" would never
// be a key of its own: every header name written under it would become one,
// and no constructor can list those in advance the way this one lists its
// seven. The environment cannot express a mapping at all.
// Authorization, the header this would mostly be used for, has its own key
// above.
//
// A ROUTE PREFIX to trim is a fact about the far service's own routes rather
// than a deployment setting: the call site names it once as the constant it
// also builds its paths from, so the two cannot drift. A key here would let
// them, and the symptom would be a doubled prefix answering 404 — which reads
// as a missing route rather than as a bad setting.
//
// A LOGGER is not a value any YAML could hold. The application installs its
// own on the client it constructs.
func NewClientConfig(v *viper.Viper) *ClientConfig {
	return &ClientConfig{
		BaseURL:  v.GetString("fiber.client.base_url"),
		Token:    v.GetString("fiber.client.token"),
		Username: v.GetString("fiber.client.username"),
		Password: v.GetString("fiber.client.password"),
		Retries:  v.GetInt("fiber.client.retries"),

		// Read through splitList, so the environment accepts commas or
		// spaces; see splitList in splitlist.go for why the comma spelling
		// would otherwise arrive as one element.
		NoRetryMethods: splitList(v, "fiber.client.no_retry_methods"),

		Insecure: v.GetBool("fiber.client.insecure"),
	}
}

// Validate returns a joined error for every invalid or missing ClientConfig
// field.
//
// Deliberately unchecked:
//
//   - Whether anything builds a client from this section. Validate sees a
//     *ClientConfig and nothing else, so it cannot tell a configured client
//     from seven keys nobody reads.
//   - BaseURL's absence. Empty is the correct setting for a deployment that
//     calls nothing, and the client constructor is where it should be refused
//     by name for one that does. The type comment carries the argument.
//   - Token. A service that authenticates by network position rather than by
//     header needs none, so an absent one is a working configuration. See the
//     field comment.
//   - Insecure. A bool has no invalid value: both settings are meaningful and
//     an absent key reads as false, which is the safe one. What true COSTS is
//     real — every certificate accepted, expired or forged alike — but
//     that is an operator's decision about a private CA, not a malformed
//     value.
//   - Retries above any particular number. The cost of a high value is wall
//     clock rather than correctness, and no number here is wrong for every
//     deployment; the arithmetic is on the field so it can be read by someone
//     about to raise it.
//
// Every check appends rather than returning early, so one restart surfaces
// every fiber.client.* problem at once.
func (c *ClientConfig) Validate() error {
	var errs []error
	if c == nil {
		return upstream.NotInitialised("fiber.client")
	}

	// A STATED base URL is checked, an absent one is not. The two are
	// different findings: absence says this deployment calls nothing, while a
	// value that is not a URL says it meant to call something and cannot.
	//
	// The check is upstream.ParseBaseURL, the one httpclient.New makes, so
	// a value that passes here is one that constructor accepts: it parses,
	// its scheme is http or https, it names a host, and it carries no
	// userinfo. Here it runs at startup instead of when something first
	// builds a client, which may be a scheduled job hours later.
	//
	// No message quotes the value as written. Each masks any userinfo, and
	// the parse branch drops the copy of the input url.Parse puts in its own
	// error and masks any fragment the cause quotes. Both halves matter: a
	// password with a space in it fails the parse before the userinfo case
	// is ever reached, and one holding a "/" fails it as an invalid port
	// that quotes the password.
	if c.BaseURL != "" {
		_, err := upstream.ParseBaseURL("fiber.client.base_url", c.BaseURL,
			loggedCredential+" — put a bearer credential in "+
				"fiber.client.token instead, or a digest login in "+
				"fiber.client.username and fiber.client.password")
		if err != nil {
			errs = append(errs, err)
		}
	}

	// A digest login is two halves, and one without the other is a
	// variable that never reached the process rather than a choice: a
	// username alone answers every challenge with an empty password and
	// spends a login attempt on each call, which a device that locks an
	// account after a few failures turns into an outage.
	if (c.Username == "") != (c.Password == "") {
		errs = append(errs, errors.New("fiber.client.username and "+
			"fiber.client.password go together: set both for a digest "+
			"login, or neither"))
	}

	// A server takes one kind of credential. A client holding two would
	// send the bearer on every request and the digest answer on the retry,
	// leaving which of them logged in to the server's order of checks.
	if c.Token != "" && (c.Username != "" || c.Password != "") {
		errs = append(errs, errors.New("fiber.client.token and a digest "+
			"login (fiber.client.username, fiber.client.password) are two "+
			"credentials for one server: keep the one it takes"))
	}

	// Negative is not "fewer retries". httpclient.New clamps it to 0, so it
	// runs as one attempt with no retry: a value that reads as a setting
	// and acts as the default, which is the shape this package refuses
	// everywhere else. Rejecting it makes the file say what runs.
	if c.Retries < 0 {
		errs = append(errs, belowZero("fiber.client.retries", c.Retries,
			"0 already means one attempt and no retry"))
	}

	// Entries are checked, the LIST is not: an empty one is the documented
	// third setting of this key rather than a mistake, and rejecting it would
	// leave no way to say "replay everything".
	//
	// Each entry has to be one of fiber.DefaultMethods, the method set Fiber
	// itself declares, so the allowlist is Fiber's own rather than a copy
	// of it that a new method upstream would leave behind. The entry is
	// compared in upstream.NormaliseMethod's form, the one the transport
	// matches a request's method in, so "post" and "POST" are the same
	// setting here and there.
	//
	// Checked because a typo in this key is INVISIBLE at runtime: "PSOT"
	// matches no request the client will ever make, so the method it was
	// meant to exclude keeps its retries, and the only symptom is a create
	// replayed after a timeout — the one failure the key exists to prevent,
	// in a deployment whose config.yaml says it cannot happen.
	for i, m := range c.NoRetryMethods {
		if !slices.Contains(fiber.DefaultMethods,
			upstream.NormaliseMethod(m)) {
			errs = append(errs, fmt.Errorf("fiber.client.no_retry_"+
				"methods[%d] is not an HTTP method (got %q): it would match "+
				"no request the client makes, so the method it was meant to "+
				"exclude keeps its retries and nothing reports it",
				i,
				m))
		}
	}

	return errors.Join(errs...)
}

// String returns a loggable representation of ClientConfig.
//
// The pointer receiver means fmt only picks this up for a *ClientConfig.
// Printing a value copy (%v on ClientConfig, not &ClientConfig) bypasses it
// and dumps the struct fields directly — the token included.
//
// BaseURL goes through upstream.RedactUserinfo. Validate refuses a base URL
// that carries a credential, so a configuration that started has none to
// mask; the mask is for a String called on one that did not start.
//
// Username is printed: it names the account, which is what an operator
// checks first when a device refuses the login. Password is reported as
// present or not, like Token below.
//
// Token is reported as PRESENT OR NOT rather than printed. This struct holds
// a credential and the omission is deliberate, as in DatabaseConfig.String —
// but a bearer token differs from a database password in that its absence is
// legal, so a line that showed nothing at all could not distinguish an
// unauthenticated client from one whose FIBER_CLIENT_TOKEN never reached the
// process. Two words carry that; the value itself carries nothing else worth
// having in a log.
//
// NoRetryMethods DERIVES its three states rather than printing the slice,
// because the two that matter are both length zero and %v renders them
// identically as []. Nil leaves the transport its default and a stated empty
// list replays every method including POST — the one setting in this section
// that can duplicate a row — so a startup line that could not tell them
// apart would be silent about exactly the setting worth reading it for.
func (c *ClientConfig) String() string {
	if c == nil {
		return nilLabel("ClientConfig")
	}

	token := setOrNone(c.Token != "")

	methods := strings.Join(c.NoRetryMethods, ",")
	switch {
	case c.NoRetryMethods == nil:
		methods = DefaultNoRetryMethod + " (transport default)"
	case len(c.NoRetryMethods) == 0:
		methods = "none (every method is replayed)"
	}

	username := c.Username
	if username == "" {
		username = noneLabel
	}

	return fmt.Sprintf("BaseURL=%s "+
		"Token=%s "+
		"Username=%s "+
		"Password=%s "+
		"Retries=%d "+
		"NoRetryMethods=%s "+
		"Insecure=%t",
		upstream.RedactUserinfo(c.BaseURL),
		token,
		username,
		setOrNone(c.Password != ""),
		c.Retries,
		methods,
		c.Insecure,
	)
}
