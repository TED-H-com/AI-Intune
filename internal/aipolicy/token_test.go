package aipolicy

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"testing"
)

func TestTokenAndVersionMAC(t *testing.T) {
	key := []byte("0123456789abcdef0123456789abcdef")
	data := []byte("a\x00b")
	mac := func(input string, n int) string {
		h := hmac.New(sha256.New, key)
		h.Write([]byte(input))
		return hex.EncodeToString(h.Sum(nil)[:n])
	}

	token := ContentToken(key, data)
	if token != "tok:"+mac("tok1\x00a\x00b", 16) {
		t.Fatal("wrong content token")
	}
	if CheckToken(key, data) != "ct:"+mac("a\x00b", 12) {
		t.Fatal("wrong check token")
	}
	version := Version(key, "u:1:ab", 1700000000123456789, 3, data)
	if version != "ver:"+mac("ver1\x00u:1:ab\x001700000000123456789\x003\x00a\x00b", 16) {
		t.Fatal("wrong version")
	}
	if token[4:] == version[4:] || VersionAbsent != "absent" {
		t.Fatal("content token and version domains or absent version differ from spec")
	}
}

func TestVersionInputs(t *testing.T) {
	key := make([]byte, 32)
	data := []byte("abc")
	version := Version(key, "u:1:2", 42, 3, data)
	for name, changed := range map[string]string{
		"identity":    Version(key, "u:1:3", 42, 3, data),
		"change time": Version(key, "u:1:2", 43, 3, data),
		"size":        Version(key, "u:1:2", 42, 4, data),
		"data":        Version(key, "u:1:2", 42, 3, []byte("abd")),
	} {
		if version == changed {
			t.Errorf("version ignores %s", name)
		}
	}
	for _, n := range []int{0, 31, 33} {
		func() {
			defer func() {
				if recover() == nil {
					t.Errorf("key length %d did not panic", n)
				}
			}()
			Version(make([]byte, n), "u:1:2", 42, 3, data)
		}()
	}
}
