package aipolicy

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
)

// ContentToken identifies file contents under the helper's local key.
func ContentToken(key, data []byte) string {
	return "tok:" + truncatedMAC(key, data, 16)
}

// CheckToken identifies file contents under the agent's local key.
func CheckToken(key, data []byte) string {
	return "ct:" + truncatedMAC(key, data, 12)
}

func truncatedMAC(key, data []byte, n int) string {
	if len(key) != 32 {
		panic("aipolicy: invalid token key length")
	}
	mac := hmac.New(sha256.New, key)
	mac.Write(data)
	return hex.EncodeToString(mac.Sum(nil)[:n])
}
