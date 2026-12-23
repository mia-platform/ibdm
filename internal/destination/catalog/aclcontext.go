// Copyright Mia srl
// SPDX-License-Identifier: AGPL-3.0-only or Commercial

package catalog

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
)

// aclContextHeader is the request header that carries the tenant selector to the Catalog.
const aclContextHeader = "x-mia-acl-context"

// headerValue returns the value of the aclContextHeader of the selector: the base64url encoding,
// without padding (RFC 4648 section 5), of the compact JSON object of the fields set, organization
// first. HTML characters are written as they are, so the object holds the values byte for byte.
func (a ACLContext) headerValue() (string, error) {
	var buffer bytes.Buffer
	encoder := json.NewEncoder(&buffer)
	encoder.SetEscapeHTML(false)
	if err := encoder.Encode(a); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(bytes.TrimSuffix(buffer.Bytes(), []byte("\n"))), nil
}
