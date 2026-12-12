package operatorclient

import (
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strings"

	"golang.org/x/sys/unix"

	"github.com/TED-H-com/AI-Intune/internal/store"
)

// ReadServiceTokenFile verifies the opened file as well as the directory entry.
// SameFile prevents a replacement between Lstat and Open from being accepted.
func ReadServiceTokenFile(path string) (string, error) {
	before, err := os.Lstat(path)
	if errors.Is(err, os.ErrNotExist) {
		return "", fmt.Errorf("token file %s does not exist. Save a service token from Account security > Service tokens there, then run chmod 600 %s", path, path)
	}
	if err != nil {
		return "", fmt.Errorf("token file %s cannot be read: %w", path, err)
	}
	if !before.Mode().IsRegular() {
		return "", fmt.Errorf("token file %s is not a regular file. Pass the token file itself to --token-file, not a symlink or directory", path)
	}
	if before.Mode().Perm() != 0600 {
		return "", fmt.Errorf("token file %s has mode %04o. Run chmod 600 %s", path, before.Mode().Perm(), path)
	}
	fd, err := unix.Open(path, unix.O_RDONLY|unix.O_NOFOLLOW|unix.O_CLOEXEC|unix.O_NONBLOCK, 0)
	if err != nil {
		return "", fmt.Errorf("token file %s cannot be read: %w", path, err)
	}
	f := os.NewFile(uintptr(fd), "service-token")
	defer f.Close()
	after, err := f.Stat()
	if err != nil || !os.SameFile(before, after) || !after.Mode().IsRegular() || after.Mode().Perm() != 0600 {
		return "", fmt.Errorf("token file %s changed while it was read. Run the command again", path)
	}
	data, err := io.ReadAll(io.LimitReader(f, 128))
	if err != nil {
		return "", fmt.Errorf("token file %s cannot be read: %w", path, err)
	}
	secret := strings.TrimSpace(string(data))
	if !store.ValidServiceSecret(secret) {
		return "", fmt.Errorf("token file %s does not hold a service token. Save a service token from Account security > Service tokens there", path)
	}
	return secret, nil
}

func ServiceOrigin(raw string) (string, error) {
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "https" || u.Host == "" || u.Hostname() == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" || u.RawPath != "" || (u.Path != "" && u.Path != "/") || strings.TrimSpace(raw) != raw {
		return "", errors.New("service token requires an HTTPS origin without credentials, path, query or fragment")
	}
	u.Path = ""
	return u.String(), nil
}

func NewWithTokenFile(origin, path string) (*Client, error) {
	base, err := ServiceOrigin(origin)
	if err != nil {
		return nil, err
	}
	secret, err := ReadServiceTokenFile(path)
	if err != nil {
		return nil, err
	}
	transport, err := transportWithoutAmbientProxy(nil)
	if err != nil {
		return nil, err
	}
	u, _ := url.Parse(base)
	return &Client{base: u, token: secret, http: &http.Client{Timeout: requestTimeout, Transport: transport, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}}, nil
}
