package config

// The fiber.hcaptcha.* section of config.yaml.
//
// Keys in this section, with their environment-variable spellings:
//
//	fiber.hcaptcha.secret_key
//		FIBER_HCAPTCHA_SECRET_KEY
//	fiber.hcaptcha.site_verify_url
//		FIBER_HCAPTCHA_SITE_VERIFY_URL
//
// Two keys, and that is the whole section — NewHCaptchaConfig below reads
// exactly these. The environment spelling holds only for a Viper built by
// NewViper; see the package documentation.
//
// fiber.hcaptcha.secret_key belongs in the environment and never in a
// file that is committed, the same as the database pair.

import (
	"errors"
	"fmt"
	"strings"

	"github.com/mas-ony/go-toolkit/internal/upstream"
	"github.com/spf13/viper"
)

// HCaptchaConfig holds what server.HCaptcha needs to ask hCaptcha whether
// the captcha token a request carries was solved by a person. String omits
// the secret; see the note there on what it prints in its place.
//
// The check goes on the routes a bot should not reach, such as sign-up or
// a public form, rather than in the stack every request passes through,
// so the section is optional: a service with no such route leaves it
// out.
type HCaptchaConfig struct {
	// SecretKey is the site's secret from the hCaptcha dashboard, or from
	// Cap's when SiteVerifyURL names a Cap server, sent in the body of
	// every check. Required, and supplied as FIBER_HCAPTCHA_SECRET_KEY
	// rather than written in a file.
	SecretKey string

	// SiteVerifyURL is where each check is sent. Empty means
	// DefaultHCaptchaSiteVerifyURL; set it for a proxy in front of
	// hCaptcha, or for a self-hosted Cap server, as
	// https://<host>/<site key>/siteverify.
	//
	// http:// is accepted only for a host on loopback and for one named
	// without a dot, such as the container of http://cap:3000.
	SiteVerifyURL string
}

// DefaultHCaptchaSiteVerifyURL is hCaptcha's own address for checks, which
// an empty fiber.hcaptcha.site_verify_url stands for.
const DefaultHCaptchaSiteVerifyURL = "https://api.hcaptcha.com/siteverify"

// NewHCaptchaConfig reads HCaptchaConfig fields from the provided Viper
// instance.
//
// Never returns an error: absent keys and uncastable values both come back
// as zero values, which Validate rejects afterwards, except SiteVerifyURL,
// where empty is a setting of its own.
//
// This function is the authoritative list of keys the fiber.hcaptcha.*
// section supports. A key present in config.yaml but missing here is dead
// weight — Viper never looks it up, so neither the file nor an environment
// variable can supply it.
//
// Both keys are trimmed on the way in, because a stray space in either is
// always a typo and never a value.
func NewHCaptchaConfig(v *viper.Viper) *HCaptchaConfig {
	return &HCaptchaConfig{
		SecretKey: strings.TrimSpace(
			v.GetString("fiber.hcaptcha.secret_key")),
		SiteVerifyURL: strings.TrimSpace(
			v.GetString("fiber.hcaptcha.site_verify_url")),
	}
}

// Validate returns a joined error for every invalid or missing
// HCaptchaConfig field.
//
// Deliberately unchecked:
//
//   - Whether the secret is VALID. Nothing here dials, and only hCaptcha
//     can tell: a wrong secret fails every check, each answered 500 and
//     logged. So does a wrong site key or path in the URL of a Cap server.
//   - Whether any route mounts the check. Validate sees the section and
//     nothing else.
//
// No message quotes the secret, and none quotes the URL as written: each
// shows it with any userinfo masked.
//
// SecretKey is trimmed again here, as TelegramConfig's token is: a
// HCaptchaConfig built as a struct literal never passed through
// NewHCaptchaConfig.
//
// Every check appends rather than returning early, so one restart surfaces
// every fiber.hcaptcha.* problem at once.
func (c *HCaptchaConfig) Validate() error {
	var errs []error
	if c == nil {
		return upstream.NotInitialised("fiber.hcaptcha")
	}

	if strings.TrimSpace(c.SecretKey) == "" {
		errs = append(errs,
			upstream.Required("fiber.hcaptcha.secret_key", ""))
	}

	// A STATED URL is checked, an absent one is not: empty is hCaptcha's
	// own. The secret is in the body of every check, so plain http is
	// accepted for loopback, as for notification.telegram.api_url, and
	// besides for a name without a dot: that is a host nearby, such as a
	// Cap server in the same Docker network, not one on the internet. An
	// IPv6 address has no dot either, hence the colon.
	if c.SiteVerifyURL != "" {
		u, err := upstream.ParseBaseURL("fiber.hcaptcha.site_verify_url",
			c.SiteVerifyURL, loggedCredential)
		switch {
		case err != nil:
			errs = append(errs, err)
		case u.Scheme == "http" && !upstream.IsLoopback(u.Hostname()) &&
			strings.ContainsAny(u.Hostname(), ".:"):
			errs = append(errs, fmt.Errorf("fiber.hcaptcha.site_verify_url "+
				"is http://, so the secret key, which is in the body of "+
				"every check, would cross to %s in clear text: use https, "+
				"or a server on loopback or named without a dot",
				u.Hostname()))
		}
	}

	return errors.Join(errs...)
}

// String returns a loggable representation of HCaptchaConfig.
//
// The pointer receiver means fmt only picks this up for a *HCaptchaConfig.
// Printing a value copy bypasses it and dumps the struct fields directly,
// the secret included.
//
// The secret is reported as present or not, as fiber.client.token is. An
// empty SiteVerifyURL prints as the address it stands for, so the startup
// line says where checks go.
func (c *HCaptchaConfig) String() string {
	if c == nil {
		return nilLabel("HCaptchaConfig")
	}

	verify := upstream.RedactUserinfo(c.SiteVerifyURL)
	if verify == "" {
		verify = DefaultHCaptchaSiteVerifyURL + " (default)"
	}

	return fmt.Sprintf("SecretKey=%s "+
		"SiteVerifyURL=%s",
		setOrNone(c.SecretKey != ""),
		verify,
	)
}
