package aipolicy

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"strconv"
)

// VersionAbsent is the version of a missing file.
const VersionAbsent = "absent"

// ContentToken identifies file contents under the helper's local key.
func ContentToken(key, data []byte) string {
	return "tok:" + truncatedMAC(key, append([]byte("tok1\x00"), data...), 16)
}

// Version binds the inspected file's identity, metadata and contents.
func Version(key []byte, identity string, changeTime, size int64, data []byte) string {
	header := "ver1\x00" + identity + "\x00" + strconv.FormatInt(changeTime, 10) +
		"\x00" + strconv.FormatInt(size, 10) + "\x00"
	return "ver:" + truncatedMAC(key, append([]byte(header), data...), 16)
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
