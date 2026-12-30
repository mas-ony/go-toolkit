package config

// Tests for fiber_hcaptcha_config.go.
//
// What the section promises: a secret key, required and never printed; a
// site verify URL that is either empty, for hCaptcha's own, or an http(s)
// URL without userinfo, with plain http allowed to loopback and to a host
// named without a dot; and a log line that names the URL checks go to.

import "testing"

// hcaptchaBase is a configuration the hcaptcha section accepts: hCaptcha's
// own URL, with a secret. Each rule case changes it one key at a time.
var hcaptchaBase = map[string]any{
	"fiber.hcaptcha.secret_key": "0xTestSecretKey",
}

// TestHCaptchaValidate holds the section's rules, each beside the value
// that satisfies it: the required secret, and the URL forms with the two
// places plain http is allowed.
func TestHCaptchaValidate(t *testing.T) {
	t.Parallel()
	const secret = "fiber.hcaptcha.secret_key"
	const verify = "fiber.hcaptcha.site_verify_url"
	runRules(t, hcaptchaBase, asSection(NewHCaptchaConfig), []ruleCase{
		{"no secret", map[string]any{secret: nil},
			"fiber.hcaptcha.secret_key is required"},
		{"a blank secret", map[string]any{secret: " \n"},
			"fiber.hcaptcha.secret_key is required"},

		{"hCaptcha's URL spelled out",
			map[string]any{verify: DefaultHCaptchaSiteVerifyURL}, ""},
		{"a proxy on loopback",
			map[string]any{verify: "http://127.0.0.1:8080/siteverify"}, ""},
		{"a Cap server in the same Docker network",
			map[string]any{verify: "http://cap:3000/sitekey/siteverify"}, ""},
		{"http to a remote host",
			map[string]any{verify: "http://captcha.example.go.id/verify"},
			"clear text"},
		{"http to a private address",
			map[string]any{verify: "http://172.19.0.5:3000/siteverify"},
			"clear text"},
		{"http to an IPv6 address, which has no dot",
			map[string]any{verify: "http://[2001:db8::1]:3000/siteverify"},
			"clear text"},
		{"no scheme",
			map[string]any{verify: "api.hcaptcha.com/siteverify"},
			"must start with http:// or https://"},
		{"a credential in the URL",
			map[string]any{verify: "https://u:p@api.hcaptcha.com/siteverify"},
			"must not carry userinfo"},
	})
}

// String says whether the secret is set without printing it, and names
// hCaptcha's own URL when the key leaves it empty.
func TestHCaptchaString(t *testing.T) {
	t.Parallel()
	got := NewHCaptchaConfig(withKeys(hcaptchaBase, nil)).String()
	want := "SecretKey=(set) SiteVerifyURL=" + DefaultHCaptchaSiteVerifyURL +
		" (default)"
	if got != want {
		t.Errorf("String = %q, want %q", got, want)
	}
}
