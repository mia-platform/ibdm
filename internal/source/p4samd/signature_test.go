// Copyright Mia srl
// SPDX-License-Identifier: AGPL-3.0-only or Commercial

package p4samd

import (
	"net/http"
	"strconv"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestVerifyDeliveryVector checks the example of the Standard Webhooks specification, which the
// receiver guide of P4SaMD shows too.
func TestVerifyDeliveryVector(t *testing.T) {
	t.Parallel()

	const vector = "v1,g0hM9SsE+OTPJTGt/tmIKtSyZlE3uFJELVlNIOLJ1OE="
	body := `{"test": 2432232314}`
	signedAt := time.Unix(1614265330, 0)
	key, err := signingKey("whsec_MfKQ9r8GKYqrTwjUPD8ILPZIo2LaLaSw") // cspell:disable-line
	require.NoError(t, err)

	testCases := map[string]struct {
		id        string
		timestamp string
		signature string
		body      string
		now       time.Time
		expected  error
	}{
		"valid":                            {},
		"one of two signatures":            {signature: "v1,b3RoZXI= " + vector},
		"at the limit of the tolerance":    {now: signedAt.Add(timestampTolerance)},
		"another body":                     {body: `{"test": 1}`, expected: errInvalidSignature},
		"another id":                       {id: "msg_other", expected: errInvalidSignature},
		"another timestamp":                {timestamp: "1614265331", expected: errInvalidSignature},
		"no signature":                     {signature: " ", expected: errInvalidSignature},
		"another version of the signature": {signature: "v1a" + vector[2:], expected: errInvalidSignature},
		"a signature that is not base64":   {signature: "v1,%", expected: errInvalidSignature},
		"a signature without a version":    {signature: vector[3:], expected: errInvalidSignature},
		"too old":                          {now: signedAt.Add(timestampTolerance + time.Second), expected: errStaleDelivery},
		"too far in the future":            {now: signedAt.Add(-timestampTolerance - time.Second), expected: errStaleDelivery},
	}

	for name, test := range testCases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			or := func(value, fallback string) string {
				if value == "" {
					return fallback
				}
				return value
			}
			headers := http.Header{}
			headers.Set(webhookIDHeader, or(test.id, "msg_p5jXN8AQM9LWM0D4loKWxJek"))
			headers.Set(webhookTimestampHeader, or(test.timestamp, "1614265330"))
			headers.Set(webhookSignatureHeader, or(test.signature, vector))
			now := test.now
			if now.IsZero() {
				now = signedAt
			}
			require.ErrorIs(t, verifyDelivery(key, headers, []byte(or(test.body, body)), now), test.expected)
		})
	}
}

func TestVerifyDeliveryNeedsTheSignedHeaders(t *testing.T) {
	t.Parallel()

	key, err := signingKey(webhookTestSecret)
	require.NoError(t, err)
	now := time.Unix(1614265330, 0)

	for name, headers := range map[string]http.Header{
		"no id":                 signedHeaders(key, "", strconv.FormatInt(now.Unix(), 10), nil),
		"a malformed timestamp": signedHeaders(key, "evt_1", "yesterday", nil),
		"no header":             {},
	} {
		assert.ErrorIs(t, verifyDelivery(key, headers, nil, now), errInvalidSignature, name)
	}
}
