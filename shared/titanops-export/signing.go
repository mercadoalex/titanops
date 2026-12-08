package export

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"
)

// Standard Webhooks signing (https://www.standardwebhooks.com). The signature covers
// "<webhook-id>.<webhook-timestamp>.<body>" with HMAC-SHA256.
const (
	headerWebhookID        = "webhook-id"
	headerWebhookTimestamp = "webhook-timestamp"
	headerWebhookSignature = "webhook-signature"

	signingSecretPrefix = "whsec_"
	minSecretBytes      = 24
	maxSecretBytes      = 64

	// SigningTolerance is how far a timestamp may differ from the receiver's clock.
	SigningTolerance = 5 * time.Minute
)

// ErrInvalidSigningSecret is returned for a secret that is not 24 to 64 bytes of base64, optionally
// prefixed "whsec_". The secret itself is never included in the message.
var ErrInvalidSigningSecret = errors.New("invalid signing secret: want base64 of 24 to 64 bytes, optionally prefixed whsec_")

// ErrBadSignature is returned by VerifyStandardWebhook for any verification failure.
var ErrBadSignature = errors.New("webhook signature verification failed")

func parseSigningSecret(secret string) ([]byte, error) {
	s := strings.TrimPrefix(strings.TrimSpace(secret), signingSecretPrefix)
	key, err := base64.StdEncoding.DecodeString(s)
	if err != nil || len(key) < minSecretBytes || len(key) > maxSecretBytes {
		return nil, ErrInvalidSigningSecret
	}
	return key, nil
}

func signStandardWebhook(key []byte, id string, ts int64, body []byte) string {
	mac := hmac.New(sha256.New, key)
	mac.Write([]byte(id))
	mac.Write([]byte{'.'})
	mac.Write([]byte(strconv.FormatInt(ts, 10)))
	mac.Write([]byte{'.'})
	mac.Write(body)
	return "v1," + base64.StdEncoding.EncodeToString(mac.Sum(nil))
}

// VerifyStandardWebhook checks the Standard Webhooks headers on a received request against secret.
// Receivers (and tests) can use it; it accepts several space-separated signatures, as sent during
// secret rotation, and rejects timestamps outside SigningTolerance of now.
func VerifyStandardWebhook(secret string, h http.Header, body []byte, now time.Time) error {
	key, err := parseSigningSecret(secret)
	if err != nil {
		return err
	}
	id := h.Get(headerWebhookID)
	tsRaw := h.Get(headerWebhookTimestamp)
	sigs := h.Get(headerWebhookSignature)
	if id == "" || tsRaw == "" || sigs == "" {
		return ErrBadSignature
	}
	ts, err := strconv.ParseInt(tsRaw, 10, 64)
	if err != nil {
		return ErrBadSignature
	}
	if d := now.Sub(time.Unix(ts, 0)); d > SigningTolerance || d < -SigningTolerance {
		return fmt.Errorf("%w: timestamp outside tolerance", ErrBadSignature)
	}
	want := []byte(signStandardWebhook(key, id, ts, body))
	for _, cand := range strings.Fields(sigs) {
		if hmac.Equal([]byte(cand), want) {
			return nil
		}
	}
	return ErrBadSignature
}
