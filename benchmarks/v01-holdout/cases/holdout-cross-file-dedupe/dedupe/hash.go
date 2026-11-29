package dedupe

import (
	"crypto/sha256"
	"encoding/hex"
)

type Hasher interface{ Sum(string) string }

type SHA256Hasher struct{}

func (SHA256Hasher) Sum(value string) string {
	digest := sha256.Sum256([]byte(value))
	return hex.EncodeToString(digest[:])
}
