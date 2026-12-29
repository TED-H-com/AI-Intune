// Package helperdist serves independently installed policy helpers from the
// Hub's immutable bootstrap release.
package helperdist

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"
)

const maxSize = 64 << 20

// Target is a structural alias so consumers can describe the two catalog
// methods without importing the distribution package.
type Target = struct {
	Name, FileName, SHA256 string
	Size                   int64
}

type Catalog struct {
	dir     string
	targets map[string]Target
	key     [32]byte
}

func Load(dir string) (*Catalog, error) {
	c := &Catalog{dir: dir, targets: make(map[string]Target)}
	rand.Read(c.key[:])
	for _, platform := range []string{"linux", "darwin", "windows"} {
		before := len(c.targets)
		for _, arch := range []string{"amd64", "arm64"} {
			name := platform + "-" + arch
			f, target, err := inspect(dir, name)
			if errors.Is(err, os.ErrNotExist) {
				continue
			}
			if err != nil {
				return nil, fmt.Errorf("%s: %w", name, err)
			}
			f.Close()
			c.targets[name] = target
		}
		if len(c.targets) == before+1 {
			return nil, fmt.Errorf("incomplete %s policy helper pair", platform)
		}
	}
	return c, nil
}

func inspect(dir, name string) (*os.File, Target, error) {
	platform, arch, _ := strings.Cut(name, "-")
	validate := ValidateAgentELF
	suffix := ""
	switch platform {
	case "darwin":
		validate = ValidateAgentMachO
	case "windows":
		validate = ValidateAgentPE
		suffix = ".exe"
	}
	f, err := OpenNoFollow(dir, "clawctl-policy-helper-"+name+suffix)
	if err != nil {
		return nil, Target{}, err
	}
	keep := false
	defer func() {
		if !keep {
			f.Close()
		}
	}()
	info, err := f.Stat()
	if err != nil || info.Size() <= 0 || info.Size() > maxSize {
		return nil, Target{}, errors.New("invalid policy helper size")
	}
	h := sha256.New()
	if err := validate(io.TeeReader(io.LimitReader(f, maxSize+1), h), info.Size(), arch); err != nil {
		return nil, Target{}, err
	}
	after, err := f.Stat()
	if err != nil || after.Size() != info.Size() || !after.ModTime().Equal(info.ModTime()) {
		return nil, Target{}, errors.New("policy helper changed during inspection")
	}
	if _, err := f.Seek(0, io.SeekStart); err != nil {
		return nil, Target{}, err
	}
	keep = true
	return f, Target{Name: name, FileName: "clawctl-policy-helper" + suffix, SHA256: hex.EncodeToString(h.Sum(nil)), Size: info.Size()}, nil
}

func (c *Catalog) Target(platform, arch string) (Target, bool) {
	if c == nil {
		return Target{}, false
	}
	t, ok := c.targets[platform+"-"+arch]
	return t, ok
}

func (c *Catalog) signature(name, expires string) string {
	mac := hmac.New(sha256.New, c.key[:])
	io.WriteString(mac, "clawctl-helper-download/v1\x00"+name+"\x00"+expires)
	return base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
}

func (c *Catalog) Link(base string, target Target, now time.Time) (string, time.Time) {
	expires := now.UTC().Add(time.Hour).Truncate(time.Second)
	seconds := strconv.FormatInt(expires.Unix(), 10)
	return strings.TrimRight(base, "/") + "/v1/ai-policy/helper/" + target.Name + "?expires=" + seconds + "&sig=" + c.signature(target.Name, seconds), expires
}

func (c *Catalog) authorized(name, rawQuery string, now time.Time) bool {
	if c == nil {
		return false
	}
	if _, ok := c.targets[name]; !ok {
		return false
	}
	q, err := url.ParseQuery(rawQuery)
	if err != nil || len(q) != 2 || len(q["expires"]) != 1 || len(q["sig"]) != 1 {
		return false
	}
	expires, sig := q.Get("expires"), q.Get("sig")
	seconds, err := strconv.ParseInt(expires, 10, 64)
	if err != nil || strconv.FormatInt(seconds, 10) != expires || seconds <= now.Unix() || seconds > now.Add(61*time.Minute).Unix() {
		return false
	}
	// Comparing the encoded MAC also enforces the exact base64url spelling.
	return hmac.Equal([]byte(sig), []byte(c.signature(name, expires)))
}

func (c *Catalog) Download(w http.ResponseWriter, r *http.Request, now time.Time) {
	w.Header().Set("Cache-Control", "private, no-store")
	name := r.PathValue("target")
	if !c.authorized(name, r.URL.RawQuery, now) {
		http.Error(w, "Download unavailable", http.StatusNotFound)
		return
	}
	f, got, err := inspect(c.dir, name)
	if err != nil {
		http.Error(w, "Download unavailable", http.StatusNotFound)
		return
	}
	defer f.Close()
	if got != c.targets[name] {
		http.Error(w, "Download unavailable", http.StatusNotFound)
		return
	}
	w.Header().Set("Content-Type", "application/octet-stream")
	w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="%s"`, got.FileName))
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("ETag", `"sha256-`+got.SHA256+`"`)
	http.ServeContent(w, r, got.FileName, time.Time{}, f)
}
