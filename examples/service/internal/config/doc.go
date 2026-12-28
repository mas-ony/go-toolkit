// Package config loads the service's configuration: config.yaml, with
// environment variables overriding it key by key, read into the typed
// sections of github.com/mas-ony/go-toolkit/config.
//
// New validates every section this deployment uses, then the rules no
// single section can check, and reports every problem in one error, so
// one restart lists everything to fix. A misspelled key and a value that
// cannot be read both load as the zero value, though, so New reports them
// only where that is refused. With "fiber.session.cookie_secure: yes",
// the service starts with the setting off, and only the startup log shows
// it. A misspelled variable leaves the file's value in place.
//
// New logs nothing, because the logger's format depends on app.env: build
// the logger from the result, then call Log.
//
//	cfg, err := config.New("config.yaml")
//	if err != nil {
//		fmt.Fprintln(os.Stderr, err)
//		os.Exit(2)
//	}
//	log := logger.New(cfg.App.Env)
//	cfg.Log(log)
//
// # Which sections are validated
//
// Whether a section is validated depends on what switches it:
//
//   - fiber.jwt and fiber.session are switched by fiber.auth.mode, and
//     notification.whatsapp, notification.email and
//     notification.telegram by notification.channels. A switched-on
//     section is validated even when nothing supplied it, so its missing
//     keys are named at startup; a switched-off one is skipped even when
//     supplied. An absent fiber.auth.mode switches both auth sections
//     off, as an absent notification.channels switches off every channel.
//   - notification, fiber.auth, database, fiber.client, fiber.hcaptcha
//     and fiber.otel are optional: each is validated once any of its keys
//     is supplied, by the file or the environment. A heading left with no
//     keys under it counts too, and so does any non-empty variable that
//     starts with the section's name, even a DATABASE_URL exported for
//     another program.
//   - Every other section is always validated.
//
// This service sends on whatsapp only, so New refuses email and telegram
// in notification.channels, however complete their sections are. A service
// that wires a sender for one removes that channel from the rule in
// validateCrossSection.
//
// # What New leaves to its caller
//
// fiber.body_limit is checked against fileutil.MaxFileBytes, the upload
// size cap, which is set in code rather than configured. A caller that
// changes the cap assigns it before calling New, or the check holds the
// body limit against the old value.
//
// New reads configuration and nothing else: it opens no file but the
// one at path and connects to nothing. Whether the database answers is
// for the caller to check at startup, once a logger exists to report
// it.
//
// app.location is checked only for being set. The caller loads it with
// time.LoadLocation, which refuses an unknown zone, and assigns the result
// to time.Local before opening the database. Without that the process
// keeps the zone it started in, UTC in most containers, and dates shift by
// the difference between the two.
//
// # Adding a section
//
// The compiler does not notice a forgotten step;
// TestEverySectionIsListed notices the first two:
//
//  1. Give Config a field for the section, and fill it in New.
//  2. List it in sectionList. A section missing there is neither
//     validated nor logged.
//  3. If another key switches it, add a case to inUse. If a deployment
//     may leave it out, add its name to optional.
//  4. Document its keys in config.yaml.
package config
