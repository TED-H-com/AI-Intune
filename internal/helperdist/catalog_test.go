package helperdist

import (
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func executable(platform, arch string) []byte {
	b := make([]byte, 256)
	le := binary.LittleEndian
	switch platform {
	case "linux":
		copy(b, "\x7fELF\x02\x01")
		le.PutUint16(b[18:], map[string]uint16{"amd64": 62, "arm64": 183}[arch])
	case "darwin":
		le.PutUint32(b, 0xfeedfacf)
		le.PutUint32(b[4:], map[string]uint32{"amd64": 0x01000007, "arm64": 0x0100000c}[arch])
		le.PutUint32(b[12:], 2)
	case "windows":
		copy(b, "MZ")
		le.PutUint32(b[60:], 128)
		copy(b[128:], "PE")
		le.PutUint16(b[132:], map[string]uint16{"amd64": 0x8664, "arm64": 0xaa64}[arch])
		le.PutUint16(b[150:], 2)
	}
	return b
}

func release(t *testing.T, platforms ...string) string {
	t.Helper()
	dir := t.TempDir()
	if err := os.Chmod(dir, 0700); err != nil {
		t.Fatal(err)
	}
	for _, platform := range platforms {
		for _, arch := range []string{"amd64", "arm64"} {
			name := "clawctl-policy-helper-" + platform + "-" + arch
			if platform == "windows" {
				name += ".exe"
			}
			if err := os.WriteFile(filepath.Join(dir, name), executable(platform, arch), 0644); err != nil {
				t.Fatal(err)
			}
		}
	}
	return dir
}

func TestLoad(t *testing.T) {
	for _, platforms := range [][]string{{"linux", "windows", "darwin"}, {"linux", "windows"}, {}} {
		c, err := Load(release(t, platforms...))
		if err != nil || len(c.targets) != 2*len(platforms) {
			t.Fatalf("load %v: %v", platforms, err)
		}
		for _, platform := range platforms {
			for _, arch := range []string{"amd64", "arm64"} {
				file := "clawctl-policy-helper"
				if platform == "windows" {
					file += ".exe"
				}
				b := executable(platform, arch)
				got, ok := c.Target(platform, arch)
				if !ok || got != (Target{platform + "-" + arch, file, fmt.Sprintf("%x", sha256.Sum256(b)), int64(len(b))}) {
					t.Fatalf("target %s/%s: %+v", platform, arch, got)
				}
			}
		}
	}
	for name, change := range map[string]func(string) error{
		"missing": os.Remove,
		"link": func(p string) error {
			if err := os.Rename(p, p+".real"); err != nil {
				return err
			}
			return os.Symlink(p+".real", p)
		},
		"wrong arch": func(p string) error { return os.WriteFile(p, executable("linux", "arm64"), 0644) },
		"oversize":   func(p string) error { return os.Truncate(p, 64<<20+1) },
		"format":     func(p string) error { return os.WriteFile(p, bytes.Repeat([]byte("x"), 256), 0644) },
	} {
		dir := release(t, "linux")
		if err := change(filepath.Join(dir, "clawctl-policy-helper-linux-amd64")); err != nil {
			t.Fatal(err)
		}
		if _, err := Load(dir); err == nil {
			t.Errorf("accepted %s", name)
		}
	}
}

func TestDownload(t *testing.T) {
	dir := release(t, "linux", "windows")
	c, err := Load(dir)
	if err != nil {
		t.Fatal(err)
	}
	for i := range c.key {
		c.key[i] = byte(i)
	}
	now := time.Unix(1700000000, 1234)
	target, _ := c.Target("linux", "amd64")
	const base = "https://hub.example"
	link, exp := c.Link(base, target, now)
	const path = base + "/v1/ai-policy/helper/linux-amd64"
	const sig = "oWFPwJFJi2-FIlm0uvgnI71RwwgRGGppujmHxarjWUU"
	if link != path+"?expires=1700003600&sig="+sig || !exp.Equal(time.Unix(1700003600, 0)) {
		t.Fatal("link or expiration differs from the v1 vector")
	}
	get := func(c *Catalog, url string, at time.Time) *httptest.ResponseRecorder {
		mux := http.NewServeMux()
		mux.HandleFunc("GET /v1/ai-policy/helper/{target}", func(w http.ResponseWriter, r *http.Request) {
			c.Download(w, r, at)
		})
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, httptest.NewRequest("GET", url, nil))
		return w
	}
	for _, platform := range []string{"linux", "windows"} {
		item, _ := c.Target(platform, "amd64")
		u, _ := c.Link(base, item, now)
		w := get(c, u, now)
		if w.Code != 200 || !bytes.Equal(w.Body.Bytes(), executable(platform, "amd64")) {
			t.Fatalf("%s download: %d", platform, w.Code)
		}
		for key, want := range map[string]string{
			"Content-Type":           "application/octet-stream",
			"Content-Disposition":    `attachment; filename="` + item.FileName + `"`,
			"Cache-Control":          "private, no-store",
			"X-Content-Type-Options": "nosniff",
			"ETag":                   `"sha256-` + item.SHA256 + `"`,
		} {
			if w.Header().Get(key) != want {
				t.Errorf("%s: %s", key, w.Header().Get(key))
			}
		}
	}
	refuse := func(name string, c *Catalog, u string, at time.Time) {
		t.Helper()
		w := get(c, u, at)
		if w.Code != 404 || w.Body.String() != "Download unavailable\n" {
			t.Errorf("%s: got %d, want uniform 404", name, w.Code)
		}
	}
	for name, u := range map[string]string{
		"unknown":            strings.Replace(link, "linux-amd64", "linux-386", 1),
		"no expiry":          path + "?sig=" + sig,
		"no signature":       path + "?expires=1700003600",
		"extra":              link + "&other=1",
		"repeated expiry":    link + "&expires=1700003600",
		"repeated signature": link + "&sig=" + sig,
		"short":              link[:len(link)-1],
		"long":               link + "A",
		"flipped":            strings.Replace(link, sig, "A"+sig[1:], 1),
		"other target":       strings.Replace(link, "amd64", "arm64", 1),
	} {
		refuse(name, c, u, now)
	}
	// These deadlines are in range and the MAC authenticates their exact
	// spelling. Only the decimal representation should cause refusal.
	for _, raw := range []string{"+1", "01"} {
		u := path + "?expires=" + url.QueryEscape(raw) + "&sig=" + c.signature(target.Name, raw)
		refuse(raw, c, u, time.Unix(0, 0))
	}
	refuse("expired", c, link, exp.Add(time.Second))
	refuse("at expiry", c, link, exp)
	refuse("future", c, link, exp.Add(-61*time.Minute-time.Second))
	if get(c, link, exp.Add(-61*time.Minute)).Code != 200 {
		t.Fatal("refused allowed clock skew")
	}
	restarted, err := Load(dir)
	if err != nil {
		t.Fatal(err)
	}
	refuse("restart", restarted, link, now)
	file := filepath.Join(dir, "clawctl-policy-helper-linux-amd64")
	b := executable("linux", "amd64")
	b[len(b)-1]++
	if err := os.WriteFile(file, b, 0644); err != nil {
		t.Fatal(err)
	}
	refuse("digest", c, link, now)
	if err := os.Truncate(file, 128); err != nil {
		t.Fatal(err)
	}
	refuse("size", c, link, now)
}

func TestLoadLinkKeys(t *testing.T) {
	dir := release(t, "linux")
	a, err := Load(dir)
	if err != nil {
		t.Fatal(err)
	}
	b, err := Load(dir)
	if err != nil {
		t.Fatal(err)
	}
	if a.key == b.key || a.key == [len(a.key)]byte{} {
		t.Fatal("each catalog needs its own random link key")
	}
}
