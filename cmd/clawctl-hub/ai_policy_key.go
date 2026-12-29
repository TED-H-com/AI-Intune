package main

import (
	"crypto/ed25519"
	"crypto/rand"
	"errors"
	"fmt"
	"io"
	"os"

	"github.com/TED-H-com/AI-Intune/internal/aipolicy"
)

func readAIPolicyKey(path string) (ed25519.PrivateKey, error) {
	if path == "" {
		return nil, nil
	}
	info, err := os.Lstat(path)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, errors.New("file not found")
		}
		return nil, errors.New("cannot inspect file")
	}
	if !info.Mode().IsRegular() {
		return nil, errors.New("use a regular file without a symlink")
	}
	if info.Mode() != 0600 {
		return nil, errors.New("set file mode to 0600")
	}
	if info.Size() > aipolicy.MaxPrivateKeyPEM {
		return nil, errors.New("file exceeds 4 KiB")
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, errors.New("cannot open file")
	}
	defer f.Close()
	actual, err := f.Stat()
	if err != nil || !os.SameFile(info, actual) || actual.Mode() != 0600 {
		return nil, errors.New("file changed while opening")
	}
	data, err := io.ReadAll(io.LimitReader(f, aipolicy.MaxPrivateKeyPEM+1))
	if err != nil {
		return nil, errors.New("cannot read file")
	}
	key, err := aipolicy.ParsePrivateKeyPEM(data)
	if err != nil {
		return nil, errors.New("use an Ed25519 private key in PKCS#8 PEM format")
	}
	return key, nil
}

func generateAIPolicyKey(path string, out io.Writer) error {
	if path == "" {
		return errors.New("supply --out with a new key file path")
	}
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return err
	}
	data, err := aipolicy.MarshalPrivateKeyPEM(priv)
	if err != nil {
		return err
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	if err = f.Chmod(0600); err == nil {
		_, err = f.Write(data)
	}
	if err == nil {
		err = f.Sync()
	}
	if closeErr := f.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		_ = os.Remove(path)
		return err
	}
	_, err = fmt.Fprintf(out, "key_id %s\npublic_key %s\n", aipolicy.KeyID(pub), aipolicy.FormatPublicKey(pub))
	return err
}
