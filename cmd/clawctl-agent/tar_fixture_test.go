package main

import (
	"bytes"
	"strconv"
	"strings"
	"testing"
)

// patchTarMemberTypeflag rewrites one member's type in a tar archive, so a
// test can hand an executor a link or device where a file belongs. It lives
// apart from the Hub-backed tests, which do not build on Windows.
func patchTarMemberTypeflag(t *testing.T, raw []byte, name string, typeflag byte, body []byte) []byte {
	t.Helper()
	out := append([]byte(nil), raw...)
	for off := 0; off+512 <= len(out); {
		hdr := out[off : off+512]
		if bytes.Equal(hdr, make([]byte, 512)) {
			break
		}
		size := tarOctal(t, hdr[124:136])
		entryName := cString(hdr[:100])
		dataAt := off + 512
		padded := int((size + 511) &^ 511)
		if dataAt+padded > len(out) {
			t.Fatalf("tar member %q overruns the archive", entryName)
		}
		if entryName == name {
			if int(size) != len(body) || !bytes.Equal(out[dataAt:dataAt+len(body)], body) {
				t.Fatalf("tar member %q body missing before typeflag patch", name)
			}
			hdr[156] = typeflag
			putTarChecksum(hdr)
			return out
		}
		off = dataAt + padded
	}
	t.Fatalf("tar member %s not found", name)
	return nil
}

func cString(field []byte) string {
	if i := bytes.IndexByte(field, 0); i >= 0 {
		field = field[:i]
	}
	return string(field)
}

func tarOctal(t *testing.T, field []byte) int64 {
	t.Helper()
	s := strings.Trim(string(field), " \x00")
	if s == "" {
		return 0
	}
	n, err := strconv.ParseInt(s, 8, 64)
	if err != nil {
		t.Fatal(err)
	}
	return n
}

func putTarChecksum(hdr []byte) {
	for i := 148; i < 156; i++ {
		hdr[i] = ' '
	}
	sum := 0
	for _, c := range hdr {
		sum += int(c)
	}
	octal := strconv.FormatInt(int64(sum), 8)
	for len(octal) < 6 {
		octal = "0" + octal
	}
	copy(hdr[148:154], octal)
	hdr[154] = 0
	hdr[155] = ' '
}
