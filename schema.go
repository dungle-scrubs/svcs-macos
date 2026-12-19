// Package svcs is the module root and exposes the embedded JSON Schema.
//
// Owns: //go:embed of svcs.schema.json so internal packages can read
// the canonical schema without a runtime file dependency.
// Does NOT own: any business logic.
package svcs

import _ "embed"

//go:embed svcs.schema.json
var SchemaJSON []byte
