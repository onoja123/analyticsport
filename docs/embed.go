package docs

import _ "embed"

//go:embed openapi.json
var OpenAPI []byte

//go:embed reference.html
var ReferenceHTML []byte
