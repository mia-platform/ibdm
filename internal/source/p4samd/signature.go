// Copyright Mia srl
// SPDX-License-Identifier: AGPL-3.0-only or Commercial

package p4samd

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"time"
)

const (
	// The headers of a delivery, as Standard Webhooks defines them.
	webhookIDHeader        = "webhook-id"
	webhookTimestampHeader = "webhook-timestamp"
	webhookSignatureHeader = "webhook-signature"

	// secretPrefix starts a signing secret.
	secretPrefix = "whsec_"
	// signatureVersion starts the signatures made with HMAC-SHA256.
	signatureVersion = "v1"

	// timestampTolerance is how far from now the timestamp of a delivery can be, so that an old
	// delivery cannot be replayed.
	timestampTolerance = 5 * time.Minute
)

var (
	// errInvalidSecret reports a signing secret that is not in the form P4SaMD shows it.
	errInvalidSecret = errors.New("must be " + secretPrefix + " followed by the base64 key")
	// errInvalidSignature reports a delivery that P4SaMD did not sign with the secret.
	errInvalidSignature = errors.New("missing or invalid webhook signature")
	// errStaleDelivery reports a delivery whose timestamp is too far from now.
	errStaleDelivery = errors.New("the webhook timestamp is too far from the current time")
)

// signingKey returns the key in secret. The error does not carry the secret.
func signingKey(secret string) ([]byte, error) {
	encoded, prefixed := strings.CutPrefix(secret, secretPrefix)
	key, err := base64.StdEncoding.DecodeString(encoded)
	if !prefixed || err != nil || len(key) == 0 {
		return nil, errInvalidSecret
	}
	return key, nil
}

// verifyDelivery checks that body was signed with key at a time close to now. The signature covers
// the id and the timestamp too. P4SaMD sends one signature for each valid secret, so that a secret
// can be replaced: one that matches is enough.
func verifyDelivery(key []byte, headers http.Header, body []byte, now time.Time) error {
	id, timestamp := headers.Get(webhookIDHeader), headers.Get(webhookTimestampHeader)

	mac := hmac.New(sha256.New, key)
	mac.Write([]byte(id + "." + timestamp + "."))
	mac.Write(body)
	expected := mac.Sum(nil)

	signed := false
	for candidate := range strings.FieldsSeq(headers.Get(webhookSignatureHeader)) {
		version, encoded, _ := strings.Cut(candidate, ",")
		if version != signatureVersion {
			continue
		}
		signature, err := base64.StdEncoding.DecodeString(encoded)
		signed = signed || (err == nil && hmac.Equal(signature, expected))
	}
	if id == "" || !signed {
		return errInvalidSignature
	}

	seconds, err := strconv.ParseInt(timestamp, 10, 64)
	if err != nil {
		return errInvalidSignature
	}
	if now.Sub(time.Unix(seconds, 0)).Abs() > timestampTolerance {
		return errStaleDelivery
	}
	return nil
}
