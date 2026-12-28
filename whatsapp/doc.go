// Package whatsapp sends outbound WhatsApp messages through whatsmeow.
//
// It is a narrow wrapper and deliberately one-directional: New connects and
// pairs, SendText and SendDocument deliver, Disconnect closes the socket.
// Nothing here receives, and no event handler is registered. A service that
// needs incoming messages wants whatsmeow directly, not this.
//
//	svc, err := whatsapp.New(log)
//	if err != nil {
//		log.Warn().Err(err).Msg("notifications disabled")
//		return nil // an unpaired device is a state, not a crash
//	}
//
// # Pairing is a blocking, once-per-device event
//
// On first run the credential store is empty, whatsmeow asks WhatsApp for a
// QR code, and New renders it to stdout and blocks. It keeps blocking until
// the code is scanned or the codes stop refreshing, which is minutes rather
// than seconds. A process started with an empty store therefore stalls for
// that whole window before doing anything else.
//
// Pair the device before first use, or start with an already-paired store in
// place. NewContext is the way to bound the wait; New cannot, because the
// context it passes is context.Background.
//
// An unscanned window is ErrNotPaired, not success. The client is connected
// but not logged in at that point, and returning it would hand back a
// non-nil *Service that passes every nil check and then fails at every send.
//
// Once paired, the credentials live in the store and survive restarts. A new
// QR code is needed only after an explicit logout or after the linked
// session is revoked from the phone.
//
// # A paired device waits for its network
//
// A paired device that cannot reach WhatsApp at startup is not an error. New
// returns once the first dial has failed, which takes up to 30 seconds on a
// network that drops packets, and whatsmeow keeps dialling in the
// background, waiting two seconds longer after each failure. So a server
// that is up before its internet line sends again by itself once the line
// is there. Until then every send returns an error, and whatsmeow logs each
// failed dial at error level. A send that meets a dial in progress waits for
// it first; see "Contexts" below.
//
// # The credential store is a file, and its path is a parameter
//
// whatsmeow's sqlstore backed by SQLite. The store is small and written to
// rarely, so a file avoids standing up a second server for a handful of
// rows, and the SQLite driver is pure Go — this package builds and runs
// under CGO_ENABLED=0 with no C toolchain present.
//
// The path defaults to DefaultStorePath, which is RELATIVE and therefore
// resolves against the process working directory. That is fine for one
// service on one host and wrong as soon as there are two: both would open
// the same file and fight over one device registration. Pass an explicit
// path to NewContext for anything that is not a single deployment, and put
// it on storage that survives a restart — losing the file means pairing
// again.
//
// Whoever reads the file can send as the account, so New lets only its owner
// read it, the user the service runs as. A backup has to run as that user or
// as root.
//
// # The QR code is a live credential
//
// While a code is on screen it is also emitted as an INFO log line under the
// key "qr", as a fallback for a terminal that cannot render the block. That
// line is the whole pairing payload: anyone who can read the log while the
// code is current can render it and link a device of their own. Each code
// expires with its cycle, which bounds the window rather than closing it.
//
// Pair somewhere the log is not shared, or drop the field and keep the
// terminal rendering alone.
//
// # Phone numbers are normalised, then refused rather than repaired
//
// A recipient may arrive as "+62 812-3456789". "+", spaces and hyphens
// are stripped wherever they appear; everything else survives, and a
// number still holding anything but digits afterwards is ErrInvalidPhone
// rather than a send.
//
// That narrowness is the decision. A wider filter would silently repair
// typed junk into a number nobody verified, trading a rejected send for one
// delivered to the wrong person. The dot is the case that makes it concrete:
// whatsmeow reads the user part's dot as an AGENT separator, so
// "628.1@s.whatsapp.net" is not malformed — it is a well-formed address
// naming somebody's device.
//
// Empty and malformed are deliberately different answers. A recipient that
// is empty once normalised is a silent no-op, because an unfilled phone
// column is an expected state and callers should not have to guard every
// send. A malformed one is a value somebody entered that cannot mean what it
// appears to, and silence there loses the only signal that the record needs
// fixing.
//
// # Numbers reach the logs
//
// On success the recipient's number is logged. On failure it is in the error
// text, so a caller that logs the error puts it wherever its logs go. Both
// are deliberate: without the number the line cannot say WHICH notification
// failed. If that trade is revisited, masking belongs in both places —
// suppressing the error text alone still leaves every delivered number in
// the log.
//
// # Switched off
//
// A nil *Service is safe. Every send on it returns ErrNotConfigured, as
// email's and telegram's do, and Disconnect does nothing, so a caller can
// keep a nil *Service when whatsapp is not among notification.channels and
// call it without a guard, including from a detached goroutine, where a
// panic would have nobody to catch it.
//
// A Service is safe for concurrent use: whatsmeow's SendMessage takes its
// own write lock, and this struct is read-only after New returns.
//
// # Contexts
//
// The context a send is given is its only bound: whatsmeow's transport
// applies deadlines of its own and this package adds none. That matters
// most for SendDocument, which uploads the bytes to WhatsApp's media
// servers before it sends anything and is noticeably slower than SendText.
// So a request path that needs to return passes a deadline, or hands the
// send to a worker and returns without it.
//
// One wait no context ends: whatsmeow holds a lock while it dials, so a send
// that meets a dial in progress returns only after it, up to 30 seconds on a
// network that drops packets. Where a request must not wait that long, only
// the worker will do.
//
// # What the tests hold in place
//
// There is no integration suite, and the reason is not that one would be
// hard to write. It is that a meaningful one would need a paired device and
// would send real messages to a real phone on every run, which is not a
// thing to put in CI. Everything below is what can be held without that.
//
// The seam is a Service whose client is a NIL *whatsmeow.Client. Service
// holds a concrete type rather than an interface, so nothing can be
// substituted for it, and whatsmeow's own nil guards turn every send into a
// predictable error. That reaches the no-op paths, the normalisation, the
// ErrInvalidPhone rejection, the error wrapping and the log lines — which is
// to say everything this package decides about a send. One test drives a
// real client instead: a made-up paired device, on a transport that refuses
// every dial, has to be kept and to dial again.
//
// Those guards are not uniform. SendMessage checks for a nil client on
// entry. Upload encrypts the whole payload first and fails with the same
// ErrClientIsNil two calls deep, when it reaches the media connection.
// Connect has no guard at all and would panic, which is harmless only
// because this package calls it on nothing but a client NewClient has just
// built. All of this is as whatsmeow's source reads at the pinned version;
// re-read it before relying on any of it for a new call site.
//
// Every JID is built in one place, recipient, which hands it back, so a
// test reads the server it carries directly. What no call can show is a
// second place building one: a send path that called types.NewJID itself
// with the group server would pass every behavioural test here. So one
// test also parses this package's own source and asserts that every
// types.NewJID call uses the user server and that there is exactly one of
// them — meaning a send path added later has to resolve its number through
// recipient rather than inheriting silence.
package whatsapp
