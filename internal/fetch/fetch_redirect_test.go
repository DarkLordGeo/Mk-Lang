// Why: an archive's url names https, and a server's redirect must not move
// the GET onto plain http, nor carry a netrc password to a host the entry
// does not name.
// What: tests of Fetcher.Archive's redirects (an https URL never continues
// over http; http on this machine stays usable) and of its netrc
// credentials (sent over https to the entry's host and port only), of
// Fetcher.Get (the same GET, no hash), and the hostNet helper that gives
// local test servers remote host names.
// How: httptest servers, TLS ones with the test certificate (valid for
// example.com and *.example.com), reached through a client whose dialer
// routes each host:port to a local listener; every server counts its
// requests and records the Authorization header it saw.

package fetch

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"net"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"mk/internal/git"
)

// hostNet routes host:port names to local listeners, so a test can name
// remote https hosts while every connection stays on this machine.
type hostNet struct {
	t     *testing.T
	roots *x509.CertPool
	route map[string]string // "host:port" to the listener's address
}

func newHostNet(t *testing.T) *hostNet {
	return &hostNet{t: t, roots: x509.NewCertPool(), route: map[string]string{}}
}

// hit is what one server saw: each request's path and Authorization.
type hit struct {
	mu    sync.Mutex
	paths []string
	auths []string
}

func (h *hit) add(r *http.Request) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.paths = append(h.paths, r.URL.Path)
	h.auths = append(h.auths, r.Header.Get("Authorization"))
}

func (h *hit) count() int {
	h.mu.Lock()
	defer h.mu.Unlock()
	return len(h.paths)
}

func (h *hit) authList() []string {
	h.mu.Lock()
	defer h.mu.Unlock()
	return slices.Clone(h.auths)
}

// handler answers each path in redirects with a 302 to its target, serves
// body for any other path, and records every request in h.
func handler(h *hit, body []byte, redirects map[string]string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		h.add(r)
		if loc, ok := redirects[r.URL.Path]; ok {
			http.Redirect(w, r, loc, http.StatusFound)
			return
		}
		w.Write(body)
	}
}

// tls starts a TLS server reached as hostport ("name:port").
func (n *hostNet) tls(hostport string, hf http.HandlerFunc) *httptest.Server {
	n.t.Helper()
	srv := httptest.NewTLSServer(hf)
	n.t.Cleanup(srv.Close)
	cert := srv.Certificate()
	name, _, _ := net.SplitHostPort(hostport)
	if err := cert.VerifyHostname(name); err != nil {
		n.t.Fatalf("the test certificate does not name %s: %v", name, err)
	}
	n.roots.AddCert(cert)
	n.route[hostport] = srv.Listener.Addr().String()
	return srv
}

// plain starts an http server; with hostport "" it is reached by its own
// loopback address only.
func (n *hostNet) plain(hostport string, hf http.HandlerFunc) *httptest.Server {
	n.t.Helper()
	srv := httptest.NewServer(hf)
	n.t.Cleanup(srv.Close)
	if hostport != "" {
		n.route[hostport] = srv.Listener.Addr().String()
	}
	return srv
}

// client is a client that trusts the test certificate and dials each
// routed host:port at its listener (anything else as named).
func (n *hostNet) client() *http.Client {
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

func basic(login, pass string) string {
	return "Basic " + base64.StdEncoding.EncodeToString([]byte(login+":"+pass))
}

// TestArchiveRedirectScheme: a GET that has been on https never continues
// over plain http, to another host or to this machine, and the http server
// sees no request; https to https and http to http on this machine are
// followed.
func TestArchiveRedirectScheme(t *testing.T) {
	arch := tarGz(t, []entry{{name: "p/a.mk", body: "x"}})
	want := Sum(arch)
	cases := []struct {
		name string
		// build starts the servers and returns the URL to fetch and the
		// server that must see no request when the redirect is refused.
		build   func(n *hostNet) (start string, end *hit)
		refused bool
	}{
		{"https to http on another host", func(n *hostNet) (string, *hit) {
			end := &hit{}
			n.plain("plain.example.com:80", handler(end, arch, nil))
			n.tls("pkg.example.com:443", handler(&hit{}, nil, map[string]string{"/a.tar.gz": "http://plain.example.com/a.tar.gz"}))
			return "https://pkg.example.com/a.tar.gz", end
		}, true},
		{"https to http on the same host", func(n *hostNet) (string, *hit) {
			end := &hit{}
			n.plain("pkg.example.com:80", handler(end, arch, nil))
			n.tls("pkg.example.com:443", handler(&hit{}, nil, map[string]string{"/a.tar.gz": "http://pkg.example.com/a.tar.gz"}))
			return "https://pkg.example.com/a.tar.gz", end
		}, true},
		{"https to http on this machine", func(n *hostNet) (string, *hit) {
			end := &hit{}
			local := n.plain("", handler(end, arch, nil))
			n.tls("pkg.example.com:443", handler(&hit{}, nil, map[string]string{"/a.tar.gz": local.URL + "/a.tar.gz"}))
			return "https://pkg.example.com/a.tar.gz", end
		}, true},
		{"https on this machine to http on this machine", func(n *hostNet) (string, *hit) {
			end := &hit{}
			local := n.plain("", handler(end, arch, nil))
			srv := n.tls("example.com:443", handler(&hit{}, nil, map[string]string{"/a.tar.gz": local.URL + "/a.tar.gz"}))
			return srv.URL + "/a.tar.gz", end
		}, true},
		{"http, then https, then http", func(n *hostNet) (string, *hit) {
			end := &hit{}
			last := n.plain("", handler(end, arch, nil))
			n.tls("pkg.example.com:443", handler(&hit{}, nil, map[string]string{"/a.tar.gz": last.URL + "/a.tar.gz"}))
			first := n.plain("", handler(&hit{}, nil, map[string]string{"/a.tar.gz": "https://pkg.example.com/a.tar.gz"}))
			return first.URL + "/a.tar.gz", end
		}, true},
		{"https to https on another host", func(n *hostNet) (string, *hit) {
			end := &hit{}
			n.tls("other.example.com:443", handler(end, arch, nil))
			n.tls("pkg.example.com:443", handler(&hit{}, nil, map[string]string{"/a.tar.gz": "https://other.example.com/a.tar.gz"}))
			return "https://pkg.example.com/a.tar.gz", end
		}, false},
		{"http to http on this machine", func(n *hostNet) (string, *hit) {
			end := &hit{}
			last := n.plain("", handler(end, arch, nil))
			first := n.plain("", handler(&hit{}, nil, map[string]string{"/a.tar.gz": last.URL + "/a.tar.gz"}))
			return first.URL + "/a.tar.gz", end
		}, false},
		{"http on this machine to https", func(n *hostNet) (string, *hit) {
			end := &hit{}
			n.tls("pkg.example.com:443", handler(end, arch, nil))
			first := n.plain("", handler(&hit{}, nil, map[string]string{"/a.tar.gz": "https://pkg.example.com/a.tar.gz"}))
			return first.URL + "/a.tar.gz", end
		}, false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			n := newHostNet(t)
			start, end := c.build(n)
			f := &Fetcher{Client: n.client(), Netrc: git.ParseNetrc(nil)}
			b, _, err := f.Archive(start, want)
			if c.refused {
				if err == nil || reason(err) != ReasonFetch {
					t.Fatalf("Archive(%s) = %d bytes, %v; want a refused redirect (reason fetch)", start, len(b), err)
				}
				if !strings.Contains(err.Error(), "redirect") {
					t.Errorf("error %q does not name the redirect", err)
				}
				if end.count() != 0 {
					t.Errorf("the redirect's target saw %d requests, want 0", end.count())
				}
				return
			}
			if err != nil {
				t.Fatalf("Archive(%s): %v", start, err)
			}
			if Sum(b) != want || end.count() != 1 {
				t.Errorf("got %d bytes, the target saw %d requests; want the archive and 1", len(b), end.count())
			}
		})
	}
}

// TestArchiveRedirectLimit: a chain of more than ten redirects is refused.
func TestArchiveRedirectLimit(t *testing.T) {
	n := newHostNet(t)
	loop := &hit{}
	srv := n.plain("", handler(loop, nil, map[string]string{"/a.tar.gz": "/a.tar.gz"}))
	f := &Fetcher{Client: n.client(), Netrc: git.ParseNetrc(nil)}
	if _, _, err := f.Archive(srv.URL+"/a.tar.gz", Hash{}); err == nil || reason(err) != ReasonFetch {
		t.Fatalf("err %v, want reason fetch", err)
	}
	if got := loop.count(); got != 10 {
		t.Errorf("requests %d, want 10", got)
	}
}

// TestArchiveNetrc: a netrc entry's login and password go as basic
// authentication over https to the host and port of the URL fetched, the
// first request and a redirect to that same host and port; never over
// http, to another host, to a subdomain, or to the same name on another
// port.
func TestArchiveNetrc(t *testing.T) {
	arch := tarGz(t, []entry{{name: "p/a.mk", body: "x"}})
	want := Sum(arch)
	netrc := git.ParseNetrc([]byte("machine pkg.example.com login ann password s3cret\n" +
		"machine example.com login root password r00t\n" +
		"machine 127.0.0.1 login loop password l00p\n"))
	pkgAuth, rootAuth := basic("ann", "s3cret"), basic("root", "r00t")
	type server struct {
		hostport  string // "" for a plain server on its loopback address
		redirects map[string]string
		want      []string // the Authorization of each request it sees
	}
	cases := []struct {
		name    string
		start   string
		servers []server
	}{
		{"the entry's host", "https://pkg.example.com/a.tar.gz", []server{
			{"pkg.example.com:443", nil, []string{pkgAuth}},
		}},
		{"a host with no entry", "https://other.example.com/a.tar.gz", []server{
			{"other.example.com:443", nil, []string{""}},
		}},
		{"a redirect on the same host and port", "https://pkg.example.com/a.tar.gz", []server{
			{"pkg.example.com:443", map[string]string{"/a.tar.gz": "/b/a.tar.gz"}, []string{pkgAuth, pkgAuth}},
		}},
		{"a redirect to another host", "https://pkg.example.com/a.tar.gz", []server{
			{"pkg.example.com:443", map[string]string{"/a.tar.gz": "https://other.example.com/a.tar.gz"}, []string{pkgAuth}},
			{"other.example.com:443", nil, []string{""}},
		}},
		{"a redirect to another host that has an entry", "https://other.example.com/a.tar.gz", []server{
			{"other.example.com:443", map[string]string{"/a.tar.gz": "https://pkg.example.com/a.tar.gz"}, []string{""}},
			{"pkg.example.com:443", nil, []string{""}},
		}},
		{"a redirect to a subdomain", "https://example.com/a.tar.gz", []server{
			{"example.com:443", map[string]string{"/a.tar.gz": "https://pkg.example.com/a.tar.gz"}, []string{rootAuth}},
			{"pkg.example.com:443", nil, []string{""}},
		}},
		{"a redirect to another port", "https://pkg.example.com/a.tar.gz", []server{
			{"pkg.example.com:443", map[string]string{"/a.tar.gz": "https://pkg.example.com:8443/a.tar.gz"}, []string{pkgAuth}},
			{"pkg.example.com:8443", nil, []string{""}},
		}},
		{"an explicit default port", "https://pkg.example.com:443/a.tar.gz", []server{
			{"pkg.example.com:443", map[string]string{"/a.tar.gz": "https://PKG.example.com/b.tar.gz"}, []string{pkgAuth, pkgAuth}},
		}},
		{"http on this machine", "", []server{
			{"", nil, []string{""}},
		}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			n := newHostNet(t)
			hits := make([]*hit, len(c.servers))
			start := c.start
			for i, s := range c.servers {
				hits[i] = &hit{}
				if s.hostport == "" {
					srv := n.plain("", handler(hits[i], arch, s.redirects))
					start = srv.URL + "/a.tar.gz"
					continue
				}
				n.tls(s.hostport, handler(hits[i], arch, s.redirects))
			}
			f := &Fetcher{Client: n.client(), Netrc: netrc}
			b, _, err := f.Archive(start, want)
			if err != nil {
				t.Fatalf("Archive(%s): %v", start, err)
			}
			if Sum(b) != want {
				t.Fatalf("got %d bytes, not the archive", len(b))
			}
			for i, s := range c.servers {
				if got := hits[i].authList(); !slices.Equal(got, s.want) {
					t.Errorf("server %d (%s) saw Authorization %q, want %q", i, s.hostport, got, s.want)
				}
			}
		})
	}
}

// TestArchiveLeavesClient: the caller's client is not changed (it may be
// shared): its CheckRedirect stays as given.
func TestArchiveLeavesClient(t *testing.T) {
	arch := tarGz(t, []entry{{name: "p/a.mk", body: "x"}})
	n := newHostNet(t)
	n.tls("pkg.example.com:443", handler(&hit{}, arch, nil))
	cl := n.client()
	f := &Fetcher{Client: cl, Netrc: git.ParseNetrc(nil)}
	if _, _, err := f.Archive("https://pkg.example.com/a.tar.gz", Sum(arch)); err != nil {
		t.Fatal(err)
	}
	if cl.CheckRedirect != nil {
		t.Errorf("the caller's client has a CheckRedirect set")
	}
}

// TestGet: Get is Archive's GET with no hash: it returns the bytes, refuses
// a URL CheckURL refuses and, offline, the network (no request made), caps
// the size, and follows redirects by the same rule.
func TestGet(t *testing.T) {
	arch := tarGz(t, []entry{{name: "p/a.mk", body: "x"}})
	n := newHostNet(t)
	h := &hit{}
	n.plain("plain.example.com:80", handler(&hit{}, arch, nil))
	n.tls("pkg.example.com:443", handler(h, arch, map[string]string{"/old.tar.gz": "http://plain.example.com/a.tar.gz"}))
	f := &Fetcher{Client: n.client(), Netrc: git.ParseNetrc([]byte("machine pkg.example.com login ann password s3cret\n"))}
	b, err := f.Get("https://pkg.example.com/a.tar.gz")
	if err != nil || !bytes.Equal(b, arch) {
		t.Fatalf("Get: %d bytes, %v", len(b), err)
	}
	if got := h.authList(); !slices.Equal(got, []string{basic("ann", "s3cret")}) {
		t.Errorf("Authorization %q", got)
	}
	if _, err := f.Get("https://pkg.example.com/old.tar.gz"); reason(err) != ReasonFetch || !strings.Contains(err.Error(), "redirect") {
		t.Errorf("redirect to http: %v", err)
	}
	if _, err := f.Get("http://plain.example.com/a.tar.gz"); reason(err) != ReasonInvalid {
		t.Errorf("http elsewhere: %v", err)
	}
	small := &Fetcher{Client: n.client(), Netrc: git.ParseNetrc(nil), MaxArchive: int64(len(arch) - 1)}
	if _, err := small.Get("https://pkg.example.com/a.tar.gz"); reason(err) != ReasonUnsafeArchive {
		t.Errorf("over MaxArchive: %v", err)
	}
	before := h.count()
	off := &Fetcher{Client: n.client(), Offline: true}
	if _, err := off.Get("https://pkg.example.com/a.tar.gz"); reason(err) != ReasonOffline {
		t.Errorf("offline: %v", err)
	}
	if h.count() != before {
		t.Errorf("an offline Get made a request")
	}
}
