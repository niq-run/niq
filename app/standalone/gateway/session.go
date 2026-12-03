package gateway

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"strconv"
	"strings"
	"time"
)

// Browser sessions are what lets a plain <form> login replace the HTTP Basic
// dialog. Many embedded WebViews — WeChat's in particular — never surface the
// browser-native Basic-auth prompt, so a user opening the gateway there sees an
// empty 401. Instead the operator logs in once through our own page and the
// gateway then answers with a signed cookie on subsequent requests.
//
// The cookie carries no secret and needs no server-side store: it is
// `expiry.HMAC(expiry)`, keyed by the current credentials. Rotating the
// password therefore invalidates every outstanding session, which is exactly
// the desired coupling.

const sessionCookieName = "niq_session"

// sessionTTL is how long a login lasts. Long enough to be unobtrusive on a
// phone, short enough that a lost device is not indefinitely trusted.
const sessionTTL = 7 * 24 * time.Hour

// sessionKey derives the signing key from the basic-auth pair. Both parts are
// mixed so neither a leaked username nor a leaked password alone forges a
// session, and a password change yields a different key.
func sessionKey(user, pass string) []byte {
	sum := sha256.Sum256([]byte(user + "\x00" + pass))
	return sum[:]
}

// sessionValue builds a signed cookie value valid until now+sessionTTL.
func sessionValue(user, pass string, now time.Time) string {
	exp := strconv.FormatInt(now.Add(sessionTTL).Unix(), 10)
	return exp + "." + sessionSig(user, pass, exp)
}

func sessionSig(user, pass, payload string) string {
	mac := hmac.New(sha256.New, sessionKey(user, pass))
	mac.Write([]byte(payload))
	return hex.EncodeToString(mac.Sum(nil))
}

// validSessionValue reports whether value is a well-formed, correctly signed,
// not-yet-expired session for this credential pair.
func validSessionValue(user, pass, value string, now time.Time) bool {
	payload, sig, ok := strings.Cut(value, ".")
	if !ok || payload == "" || sig == "" {
		return false
	}
	want := sessionSig(user, pass, payload)
	if !hmac.Equal([]byte(sig), []byte(want)) {
		return false
	}
	exp, err := strconv.ParseInt(payload, 10, 64)
	if err != nil {
		return false
	}
	return now.Unix() < exp
}
