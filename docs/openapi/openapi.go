// Package openapi embeds the OpenAPI description of the operator API, so a Hub
// serves the copy that was checked against its own routes.
package openapi

import _ "embed"

// OperatorV1 is the OpenAPI 3.1 document in operator-v1.json. Callers must not
// modify it.
//
//go:embed operator-v1.json
var OperatorV1 []byte
