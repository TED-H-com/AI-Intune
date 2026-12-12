package artifact

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"errors"
	"io"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"slices"
	"sync"
	"testing"
	"time"
)

const proxyTestRegistryAddress = "registry.npmjs.org:443"

// proxyTestNetwork stands in for the Internet. The fetcher's dialer reaches
// only the fake proxy and, for a direct connection, the fake registry; the
// proxy tunnels every CONNECT to the fake registry and records its target.
type proxyTestNetwork struct {
	proxy    *httptest.Server
	registry *httptest.Server
	client   *http.Client

	mu       sync.Mutex
	connects []string
	dials    []string
}

func newProxyTestNetwork(t *testing.T, registryCert tls.Certificate, roots *x509.CertPool) *proxyTestNetwork {
	t.Helper()
	network := &proxyTestNetwork{}
	tarball := []byte("tarball bytes through the proxy")
	network.registry = httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/openclaw/"+fetchTestVersion {
			http.NotFound(w, r)
			return
		}
		writeMetadata(t, w, ProductionRegistryOrigin+"/openclaw/-/openclaw-"+fetchTestVersion+".tgz", tarball, "^22.0.0")
	}))
	network.registry.TLS = &tls.Config{Certificates: []tls.Certificate{registryCert}}
	network.registry.StartTLS()
	t.Cleanup(network.registry.Close)

	network.proxy = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodConnect {
			http.Error(w, "CONNECT only", http.StatusMethodNotAllowed)
			return
		}
		network.mu.Lock()
		network.connects = append(network.connects, r.Host)
		network.mu.Unlock()
		upstream, err := net.Dial("tcp", network.registry.Listener.Addr().String())
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadGateway)
			return
		}
		w.WriteHeader(http.StatusOK)
		conn, buffered, err := http.NewResponseController(w).Hijack()
		if err != nil {
			upstream.Close()
			return
		}
		go func() {
			_, _ = io.Copy(upstream, buffered)
			upstream.Close()
		}()
		_, _ = io.Copy(conn, upstream)
		conn.Close()
	}))
	t.Cleanup(network.proxy.Close)

	dialer := &net.Dialer{Timeout: 5 * time.Second}
	network.client = &http.Client{Transport: &http.Transport{
		TLSClientConfig: &tls.Config{RootCAs: roots, MinVersion: tls.VersionTLS12},
		DialContext: func(ctx context.Context, protocol, address string) (net.Conn, error) {
			network.mu.Lock()
			network.dials = append(network.dials, address)
			network.mu.Unlock()
			switch address {
			case network.proxy.Listener.Addr().String():
				return dialer.DialContext(ctx, protocol, address)
			case proxyTestRegistryAddress:
				return dialer.DialContext(ctx, protocol, network.registry.Listener.Addr().String())
			}
			return nil, errors.New("the test network has no route to " + address)
		},
	}}
	return network
}

func (n *proxyTestNetwork) seen() (connects, dials []string) {
	n.mu.Lock()
	defer n.mu.Unlock()
	return slices.Clone(n.connects), slices.Clone(n.dials)
}

// productionFetcher builds the fetcher with the production registry policy
// and the test network's dialer and trust roots.
func (n *proxyTestNetwork) productionFetcher(t *testing.T) *Fetcher {
	t.Helper()
	fetcher, err := newFetcher(fetcherConfig{
		artifactsDir: filepath.Join(t.TempDir(), "artifacts"), registryURL: ProductionRegistryOrigin,
		client: n.client, metadataTimeout: 5 * time.Second, downloadTimeout: 5 * time.Second,
		now: func() time.Time { return fetchTestNow },
	})
	if err != nil {
		t.Fatal(err)
	}
	return fetcher
}

func setProxyEnvironment(t *testing.T, httpsProxy, noProxy string) {
	t.Helper()
	for _, name := range []string{"HTTPS_PROXY", "https_proxy"} {
		t.Setenv(name, httpsProxy)
	}
	for _, name := range []string{"HTTP_PROXY", "http_proxy", "REQUEST_METHOD"} {
		t.Setenv(name, "")
	}
	for _, name := range []string{"NO_PROXY", "no_proxy"} {
		t.Setenv(name, noProxy)
	}
}

func TestFetcherReachesRegistryThroughHTTPSProxy(t *testing.T) {
	ca, roots := newProxyTestCA(t)
	network := newProxyTestNetwork(t, ca.issue(t, "registry.npmjs.org"), roots)
	setProxyEnvironment(t, network.proxy.URL, "")

	plan, err := network.productionFetcher(t).PreviewPlan(t.Context(), "openclaw", fetchTestVersion)
	if err != nil {
		t.Fatalf("PreviewPlan through the proxy: %v", err)
	}
	if plan.RegistryOrigin != ProductionRegistryOrigin ||
		plan.TarballURL != ProductionRegistryOrigin+"/openclaw/-/openclaw-"+fetchTestVersion+".tgz" {
		t.Fatalf("plan origin %q, tarball %q", plan.RegistryOrigin, plan.TarballURL)
	}
	connects, dials := network.seen()
	if !slices.Equal(connects, []string{proxyTestRegistryAddress}) {
		t.Fatalf("proxy CONNECT targets = %q, want only %s", connects, proxyTestRegistryAddress)
	}
	if slices.Contains(dials, proxyTestRegistryAddress) {
		t.Fatalf("fetcher dialed the registry directly although HTTPS_PROXY is set: %q", dials)
	}
}

func TestFetcherThroughProxyStillVerifiesRegistryCertificate(t *testing.T) {
	trusted, roots := newProxyTestCA(t)
	untrusted, _ := newProxyTestCA(t)
	for name, cert := range map[string]tls.Certificate{
		"certificate for another host":     trusted.issue(t, "registry.example.org"),
		"certificate from an untrusted CA": untrusted.issue(t, "registry.npmjs.org"),
	} {
		t.Run(name, func(t *testing.T) {
			network := newProxyTestNetwork(t, cert, roots)
			setProxyEnvironment(t, network.proxy.URL, "")
			_, err := network.productionFetcher(t).PreviewPlan(t.Context(), "openclaw", fetchTestVersion)
			var verifyErr *tls.CertificateVerificationError
			if !errors.Is(err, ErrRegistryUnreachable) || !errors.As(err, &verifyErr) {
				t.Fatalf("PreviewPlan err = %v, want a certificate verification failure", err)
			}
			if connects, _ := network.seen(); !slices.Equal(connects, []string{proxyTestRegistryAddress}) {
				t.Fatalf("proxy CONNECT targets = %q", connects)
			}
		})
	}
}

func TestFetcherSkipsProxyForNoProxyHosts(t *testing.T) {
	ca, roots := newProxyTestCA(t)
	network := newProxyTestNetwork(t, ca.issue(t, "registry.npmjs.org"), roots)
	setProxyEnvironment(t, network.proxy.URL, "registry.npmjs.org")

	if _, err := network.productionFetcher(t).PreviewPlan(t.Context(), "openclaw", fetchTestVersion); err != nil {
		t.Fatalf("PreviewPlan with NO_PROXY: %v", err)
	}
	connects, dials := network.seen()
	if len(connects) != 0 {
		t.Fatalf("proxy saw CONNECT %q for a NO_PROXY host", connects)
	}
	if !slices.Equal(dials, []string{proxyTestRegistryAddress}) {
		t.Fatalf("dials = %q, want one direct dial to %s", dials, proxyTestRegistryAddress)
	}
}

type proxyTestAuthority struct {
	cert *x509.Certificate
	key  *ecdsa.PrivateKey
}

func newProxyTestCA(t *testing.T) (proxyTestAuthority, *x509.CertPool) {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	template := &x509.Certificate{
		SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "proxy test CA"},
		NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour),
		IsCA: true, BasicConstraintsValid: true, KeyUsage: x509.KeyUsageCertSign,
	}
	der, err := x509.CreateCertificate(rand.Reader, template, template, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	cert, err := x509.ParseCertificate(der)
	if err != nil {
		t.Fatal(err)
	}
	roots := x509.NewCertPool()
	roots.AddCert(cert)
	return proxyTestAuthority{cert: cert, key: key}, roots
}

func (a proxyTestAuthority) issue(t *testing.T, host string) tls.Certificate {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	template := &x509.Certificate{
		SerialNumber: big.NewInt(2), Subject: pkix.Name{CommonName: host}, DNSNames: []string{host},
		NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour),
		KeyUsage: x509.KeyUsageDigitalSignature, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
	}
	der, err := x509.CreateCertificate(rand.Reader, template, a.cert, &key.PublicKey, a.key)
	if err != nil {
		t.Fatal(err)
	}
	return tls.Certificate{Certificate: [][]byte{der}, PrivateKey: key}
}
