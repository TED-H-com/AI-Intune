package main

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"fmt"
	"strings"
	"testing"
	"time"
)

// standInGateway is a tiny OpenClaw for the live tests on CI's Mac and
// Windows runners: it prints its version, accepts "config set", and as
// "gateway --port N" answers /health on 127.0.0.1:N. The broken release
// exits at once instead.
const standInGateway = `const http = require('http');
const args = process.argv.slice(2);
if (args[0] === '--version') { console.log('OpenClaw __VERSION__ (stand-in)'); process.exit(0); }
if (args[0] === 'config') { process.exit(0); }
if (args[0] === 'gateway') {
  if (__BROKEN__) { console.error('stand-in gateway refuses to start'); process.exit(1); }
  const port = Number(args[args.indexOf('--port') + 1]);
  http.createServer((req, res) => {
    res.setHeader('content-type', 'application/json');
    res.end(req.url === '/health' ? '{"ok":true,"status":"live"}' : '{}');
  }).listen(port, '127.0.0.1');
} else { process.exit(2); }
`

// standInTarball builds the npm tarball npm install -g reads: package/ with
// package.json and dist/index.js.
func standInTarball(t *testing.T, version string, broken bool) []byte {
	t.Helper()
	script := strings.ReplaceAll(standInGateway, "__VERSION__", version)
	script = strings.ReplaceAll(script, "__BROKEN__", fmt.Sprint(broken))
	files := []struct{ name, body string }{
		{"package/package.json", fmt.Sprintf(`{"name":"openclaw","version":%q,"license":"MIT"}`, version)},
		{"package/dist/index.js", script},
	}
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	for _, f := range files {
		if err := tw.WriteHeader(&tar.Header{Name: f.name, Mode: 0o644, Size: int64(len(f.body)), ModTime: time.Unix(0, 0)}); err != nil {
			t.Fatal(err)
		}
		if _, err := tw.Write([]byte(f.body)); err != nil {
			t.Fatal(err)
		}
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := gz.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}
