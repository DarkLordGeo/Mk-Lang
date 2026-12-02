// Why: a url dependency names an https archive, with or without an archive
// hash; neither path may let a redirect move the GET onto plain http, and
// both must send a private host's netrc credentials to that host alone.
// What: tests of a url Dep, hashed and hashless, whose server redirects to
// plain http (E0202 fetch, and the http server sees nothing), and whose
// host needs the netrc entry while its redirect target sees no
// credentials.
// How: httptest TLS servers with the test certificate (valid for
// example.com and *.example.com) reached through TestHooks.HTTPClient,
// whose dialer routes each host:port to a local listener; NETRC points at
// a file the test writes, so these tests do not run in parallel.

package driver

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

// urlNet routes host:port names to local listeners, so a test can name
// remote https hosts while every connection stays on this machine.
type urlNet struct {
	t     *testing.T
	roots *x509.CertPool
	route map[string]string
}

// urlHit records the Authorization header of each request a server saw.
type urlHit struct {
	mu    sync.Mutex
	auths []string
}

func (h *urlHit) seen() []string {
	h.mu.Lock()
	defer h.mu.Unlock()
	return slices.Clone(h.auths)
}

// serve starts a server reached as hostport (TLS unless plain) that
// records each request, answers 401 to one without wantAuth when wantAuth
// is set, redirects a path in redirects, and serves body for the rest.
func (n *urlNet) serve(hostport string, plain bool, wantAuth string, body []byte, redirects map[string]string) *urlHit {
	n.t.Helper()
	h := &urlHit{}
	hf := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got := r.Header.Get("Authorization")
		h.mu.Lock()
		h.auths = append(h.auths, got)
		h.mu.Unlock()
		if wantAuth != "" && got != wantAuth {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		if loc, ok := redirects[r.URL.Path]; ok {
			http.Redirect(w, r, loc, http.StatusFound)
			return
		}
		w.Write(body)
	})
	var srv *httptest.Server
	if plain {
		srv = httptest.NewServer(hf)
	} else {
		srv = httptest.NewTLSServer(hf)
		name, _, _ := net.SplitHostPort(hostport)
		if err := srv.Certificate().VerifyHostname(name); err != nil {
			n.t.Fatalf("the test certificate does not name %s: %v", name, err)
		}
		n.roots.AddCert(srv.Certificate())
	}
	n.t.Cleanup(srv.Close)
	n.route[hostport] = srv.Listener.Addr().String()
	return h
}

func (n *urlNet) client() *http.Client {
	route := n.route
	tr := &http.Transport{
		TLSClientConfig: &tls.Config{RootCAs: n.roots},
		DialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
			if a, ok := route[strings.ToLower(addr)]; ok {
				addr = a
			}
			return (&net.Dialer{}).DialContext(ctx, network, addr)
		},
	}
	n.t.Cleanup(tr.CloseIdleConnections)
	return &http.Client{Transport: tr, Timeout: time.Minute}
}

// TestDep_URLRedirectToHTTP: a url Dep's https server redirecting to plain
// http is E0202 fetch at the Dep, whether the Dep pins an archive hash or
// its tree goes to pkg.sum, and the http server sees no request.
func TestDep_URLRedirectToHTTP(t *testing.T) {
	emptyNetrc(t)
	arch := zipOf(t, "ini-1.2", iniFiles())
	for _, hashed := range []bool{true, false} {
		name := map[bool]string{true: "archive hash", false: "pkg.sum"}[hashed]
		t.Run(name, func(t *testing.T) {
			n := &urlNet{t: t, roots: x509.NewCertPool(), route: map[string]string{}}
			plain := n.serve("plain.example.com:80", true, "", arch, nil)
			n.serve("pkg.example.com:443", false, "", nil, map[string]string{"/ini.zip": "http://plain.example.com/ini.zip"})
			hash := ""
			if hashed {
				hash = sha(arch)
			}
			app := urlApp(t, "https://pkg.example.com/ini.zip", hash)
			r := depCheck(t, app, Config{TestHooks: TestHooks{HTTPClient: n.client()}})
			e0202(t, r, "fetch", "pkg.mk:")
			if msg := r.Report.Diags[0].Diag.Message; !strings.Contains(msg, "redirect") {
				t.Errorf("message %q does not name the redirect", msg)
			}
			if got := plain.seen(); len(got) != 0 {
				t.Errorf("the http server saw %d requests, want 0", len(got))
			}
		})
	}
}

// TestDep_URLNetrc: a url Dep on a host with a netrc entry checks clean,
// the host seeing the entry's basic authentication, and the host its
// redirect names sees none; hashed and hashless alike.
func TestDep_URLNetrc(t *testing.T) {
	p := filepath.Join(t.TempDir(), "netrc")
	if err := os.WriteFile(p, []byte("machine pkg.example.com login ann password s3cret\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("NETRC", p)
	auth := "Basic " + base64.StdEncoding.EncodeToString([]byte("ann:s3cret"))
	arch := zipOf(t, "ini-1.2", iniFiles())
	for _, hashed := range []bool{true, false} {
		name := map[bool]string{true: "archive hash", false: "pkg.sum"}[hashed]
		t.Run(name, func(t *testing.T) {
			for _, redirect := range []bool{false, true} {
				n := &urlNet{t: t, roots: x509.NewCertPool(), route: map[string]string{}}
				var redirects map[string]string
				if redirect {
					redirects = map[string]string{"/ini.zip": "https://cdn.example.com/ini.zip"}
				}
				cdn := n.serve("cdn.example.com:443", false, "", arch, nil)
				pkg := n.serve("pkg.example.com:443", false, auth, arch, redirects)
				hash := ""
				if hashed {
					hash = sha(arch)
				}
				app := urlApp(t, "https://pkg.example.com/ini.zip", hash)
				clean(t, depCheck(t, app, Config{TestHooks: TestHooks{HTTPClient: n.client()}}))
				if got := pkg.seen(); !slices.Equal(got, []string{auth}) {
					t.Errorf("redirect %v: pkg.example.com saw Authorization %q, want %q", redirect, got, auth)
				}
				var wantCDN []string
				if redirect {
					wantCDN = []string{""}
				}
				if got := cdn.seen(); !slices.Equal(got, wantCDN) {
					t.Errorf("redirect %v: cdn.example.com saw Authorization %q, want %q", redirect, got, wantCDN)
				}
			}
		})
	}
}
