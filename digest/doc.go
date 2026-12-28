// Package digest speaks HTTP Digest access authentication (RFC 7616) from
// both ends: it answers a server's challenge for a client, and it issues
// challenges and checks the answers for a server.
//
// Digest is the login devices still ship with: IP cameras, door
// terminals, recorders. A Hikvision access-control terminal, for one,
// takes digest logins on its own ISAPI and offers only digest (or a basic
// login it never actually sends) when it pushes events to a server. Its
// point over basic is that the password never crosses the wire; only
// hashes of it, salted with the server's nonce, do.
//
// # The client half
//
//	ch, err := digest.ParseChallenge(resp.Header.Get("WWW-Authenticate"))
//	...
//	auth, err := ch.Answer(http.MethodGet, "/ISAPI/System/deviceInfo",
//		user, password)
//	req.Header.Set("Authorization", auth)
//
// Answer covers MD5, SHA-256 and SHA-512-256, each with or without -sess,
// and qop "auth". A challenge that offers only "auth-int" is refused with
// ErrUnsupported: answering it means hashing the request body, and no
// server this package has met asks for it. A challenge with no qop at all
// gets RFC 2069's answer, which is what such a server expects.
//
// Every challenge is answered once, with nonce count 00000001 and a fresh
// client nonce. Reusing a nonce across requests would save the server's
// 401 round trip, but the count would then have to be kept per nonce and
// shared between goroutines, and a server that has dropped the nonce
// answers 401 anyway. httpclient answers the challenge of each call
// instead, at the cost of one extra round trip per request.
//
// An empty opaque is echoed back as opaque="", because a challenge that
// carried it expects it returned: the Hikvision terminal sends
// opaque="" on every challenge.
//
// # The server half
//
//	v, err := digest.NewVerifier("events", user, password)
//	...
//	if err := v.Check(r.Method, r.RequestURI,
//		r.Header.Get("Authorization")); err != nil {
//		w.Header().Set("WWW-Authenticate", v.Challenge(
//			errors.Is(err, digest.ErrStale)))
//		w.WriteHeader(http.StatusUnauthorized)
//		return
//	}
//
// server.DigestAuth wraps exactly this as a Fiber handler, with the log
// line a refused login deserves.
//
// A Verifier offers MD5 with qop "auth". That is the algorithm every
// client implements and the only one the devices above send, so offering
// SHA-256 as well would add a code path no known caller takes. It checks
// one username and password: a route that several clients log in to
// needs a Verifier per account or a different mechanism.
//
// Its nonces carry their own issue time and an HMAC of it under a key
// drawn when the Verifier is built, so it keeps no table of them: a nonce
// is checked by recomputing its signature, and it expires NonceLifetime
// after it was issued. The cost of keeping no table is that a captured
// answer can be replayed until its nonce expires. Over TLS nobody
// captures one, and the events these logins guard are the kind a server
// is told twice without harm; a route whose effect must not repeat needs
// a replay check of its own. A restart draws a new key, so every nonce
// issued before it is refused as foreign and the client is challenged
// again, which a client that answers challenges takes in its stride.
//
// Two copies of a service draw a key each, so either one refuses the
// nonces of the other. Behind a load balancer a client therefore has to
// reach the same copy every time, or its logins fail at random.
//
// The uri an answer names has to be the request's own target, in origin
// form or as an absolute URL whose path and query are that target.
// Without the check, an answer captured for one path would be accepted on
// another, since the hash covers only the uri the client claims.
package digest
