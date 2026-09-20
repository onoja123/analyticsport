package tracker

import (
	"crypto/sha256"
	_ "embed"
	"encoding/hex"
)

//go:embed analyticsport.js
var Script []byte

var ETag = func() string {
	sum := sha256.Sum256(Script)
	return `"` + hex.EncodeToString(sum[:])[:32] + `"`
}()
