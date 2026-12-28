package install

import (
	"archive/tar"
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"io"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/JumpAsAService/Tabularia-easy-installer/engine"
)

// signed is a certificate as a company makes it: with one in between, and a key apart.
func signed(t *testing.T, change func(*x509.Certificate)) (leaf, between, key string) {
	t.Helper()
	write := func(kind string, b []byte) string {
		return string(pem.EncodeToMemory(&pem.Block{Type: kind, Bytes: b}))
	}
	make := func(c, by *x509.Certificate, signer *ecdsa.PrivateKey) (*x509.Certificate, *ecdsa.PrivateKey) {
		k, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
		if err != nil {
			t.Fatal(err)
		}
		if signer == nil {
			by, signer = c, k
		}
		der, err := x509.CreateCertificate(rand.Reader, c, by, k.Public(), signer)
		if err != nil {
			t.Fatal(err)
		}
		done, _ := x509.ParseCertificate(der)
		return done, k
	}
	now := time.Now()
	ca, caKey := make(&x509.Certificate{SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "Example CA"}, IsCA: true, BasicConstraintsValid: true, NotBefore: now.Add(-time.Hour), NotAfter: now.Add(time.Hour)}, nil, nil)
	c := &x509.Certificate{SerialNumber: big.NewInt(2), Subject: pkix.Name{CommonName: "example"}, DNSNames: []string{"tabularia.example.com"}, NotBefore: now.Add(-time.Hour), NotAfter: now.AddDate(0, 3, 0)}
	if change != nil {
		change(c)
	}
	mine, k := make(c, ca, caKey)
	der, err := x509.MarshalPKCS8PrivateKey(k)
	if err != nil {
		t.Fatal(err)
	}
	return write("CERTIFICATE", mine.Raw), write("CERTIFICATE", ca.Raw), write("PRIVATE KEY", der)
}

func nobody(t *testing.T) Home { return Home(filepath.Join(t.TempDir(), "test")) }

// The IT gives the files as it has them; whoever is wrong is told what to ask for.
func TestTheCompanysCertificate(t *testing.T) {
	leaf, between, key := signed(t, nil)
	h := nobody(t)
	for what, files := range map[string][2]string{
		"two files": {leaf + between, key}, "one file": {leaf + between + key, ""}, "the other way round": {between + leaf, key},
		"the key first": {key + leaf + between, ""}, "words around": {"Bag Attributes\r\n" + strings.ReplaceAll(leaf, "\n", "\r\n"), key}, "exchanged": {key, leaf},
		"saved on Windows": {"\ufeff" + leaf + between, "\ufeff" + key},
	} {
		s, p := h.HTTPSOf("", files[0], files[1], "")
		if p != nil {
			t.Errorf("%s: %v", what, p)
			continue
		}
		c, err := s.leaf()
		if err != nil || s.Kind != Company || s.Name != "tabularia.example.com" || c.VerifyHostname(s.Name) != nil {
			t.Errorf("%s: %+v %v", what, s, err)
		}
		if n := strings.Count(s.PEM, "BEGIN CERTIFICATE"); n != strings.Count(files[0]+files[1], "BEGIN CERTIFICATE") {
			t.Errorf("%s: %d certificates", what, n)
		}
	}

	_, _, another := signed(t, nil)
	names := func(n ...string) func(*x509.Certificate) { return func(c *x509.Certificate) { c.DNSNames = n } }
	old, _, oldKey := signed(t, func(c *x509.Certificate) { c.NotAfter = time.Now().Add(-time.Minute) })
	early, _, earlyKey := signed(t, func(c *x509.Certificate) { c.NotBefore = time.Now().Add(time.Minute) })
	bare, _, bareKey := signed(t, names())
	many, _, manyKey := signed(t, names("example.com", "tabularia.example.com"))
	any, _, anyKey := signed(t, names("*.example.com"))
	for want, all := range map[string][][3]string{
		"https_missing":  {{"", key, ""}, {"", "", "tabularia.example.com"}},
		"https_format":   {{"\x30\x82\x04", key, ""}, {strings.Replace(leaf, "MII", "AAA", 1), key, ""}},
		"https_no_key":   {{leaf, "", ""}, {leaf, leaf, ""}},
		"https_locked":   {{leaf, strings.ReplaceAll(key, "PRIVATE", "ENCRYPTED PRIVATE"), ""}, {leaf, "-----BEGIN RSA PRIVATE KEY-----\nProc-Type: 4,ENCRYPTED\nDEK-Info: AES-128-CBC,00\n\nAAAA\n-----END RSA PRIVATE KEY-----\n", ""}},
		"https_key":      {{leaf, another, ""}},
		"https_expired":  {{old, oldKey, ""}, {early, earlyKey, ""}},
		"https_nameless": {{bare, bareKey, ""}, {bare, bareKey, "example"}},
		"https_which":    {{many, manyKey, ""}, {any, anyKey, ""}, {any, anyKey, "*.example.com"}},
		"https_address":  {{leaf, key, "other.example.com"}, {any, anyKey, "a.b.example.com"}, {any, anyKey, "10.0.0.12"}, {leaf, key, "ht tp://%"}},
	} {
		for i, x := range all {
			s, p := h.HTTPSOf("", x[0], x[1], x[2])
			if p == nil || p.Code != want {
				t.Errorf("%s, %d: %+v %v", want, i, s, p)
			}
			if p != nil && strings.Contains(p.Detail, "BEGIN") {
				t.Errorf("%s says what is in the file", want)
			}
		}
	}
	for _, as := range []string{"tabularia.example.com", "https://Tabularia.example.com:8081/home", " tabularia.example.com. "} {
		if s, p := h.HTTPSOf(MadeOwn, any, anyKey, as); p != nil || s.Name != "tabularia.example.com" || s.Kind != Company {
			t.Errorf("%q: %+v %v", as, s, p)
		}
	}
	ip, _, ipKey := signed(t, func(c *x509.Certificate) { c.DNSNames, c.IPAddresses = nil, []net.IP{net.IPv4(10, 0, 0, 12)} })
	if s, p := h.HTTPSOf(Company, ip, ipKey, ""); p != nil || s.Name != "10.0.0.12" {
		t.Errorf("%+v %v", s, p)
	}
}

// What is not said again is as before; and a new certificate keeps the address of the old one.
func TestTheConnectionStaysAsItWas(t *testing.T) {
	h := nobody(t)
	reachedAt(t, "10.0.0.12")
	if s, p := h.HTTPSOf("", "", "", ""); s != nil || p != nil {
		t.Errorf("%+v %v", s, p)
	}
	for _, wrong := range [][2]string{{"yes", ""}, {InClear, "a file"}} {
		if _, p := h.HTTPSOf(wrong[0], wrong[1], "", ""); p == nil || p.Code != "https_choice" {
			t.Errorf("%q: %v", wrong, p)
		}
	}
	keep := func(kind, certificate, key, address string) *HTTPS {
		t.Helper()
		asked, p := h.HTTPSOf(kind, certificate, key, address)
		if p != nil {
			t.Fatal(p)
		}
		s, err := h.settleHTTPS(asked)
		if err != nil {
			t.Fatal(err)
		}
		return s
	}
	if s := keep("", "", "", ""); s.on() {
		t.Error("encrypted, and nobody asked")
	}
	first := keep(MadeOwn, "", "", "")
	if again, asked := keep("", "", "", ""), keep(MadeOwn, "", "", ""); again.PEM != first.PEM || asked.PEM != first.PEM {
		t.Error("the colleagues have to accept another one")
	}
	if runtime.GOOS != "windows" {
		if f, err := os.Stat(h.file(httpsFile)); err != nil || f.Mode().Perm() != 0o600 {
			t.Errorf("%v %v", f, err)
		}
	}
	reachedAt(t, "10.0.0.99")
	moved := keep("", "", "", "")
	if c, err := moved.leaf(); err != nil || moved.PEM == first.PEM || c.VerifyHostname("10.0.0.99") != nil {
		t.Errorf("the address is another, and the certificate is not: %v", err)
	}

	any, _, key := signed(t, func(c *x509.Certificate) { c.DNSNames = []string{"*.example.com"} })
	theirs := keep("", any, key, "tabularia.example.com")
	if s := keep("", "", "", ""); s.PEM != theirs.PEM || s.Name != "tabularia.example.com" {
		t.Errorf("%+v", s)
	}
	if s := keep("", "", "", "data.example.com"); s.PEM != theirs.PEM || s.Name != "data.example.com" {
		t.Errorf("only the address was to change: %+v", s)
	}
	next, _, nextKey := signed(t, func(c *x509.Certificate) { c.DNSNames = []string{"*.example.com"} })
	if s := keep("", next, nextKey, ""); s.PEM == theirs.PEM || s.Name != "data.example.com" {
		t.Errorf("only the certificate was to change: %+v", s)
	}
	pair, _ := tls.X509KeyPair([]byte(next), []byte(nextKey))
	der, err := x509.CreateCertificate(rand.Reader, &x509.Certificate{SerialNumber: big.NewInt(3), DNSNames: []string{"*.example.com"}, NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().AddDate(1, 0, 0)}, pair.Leaf, pair.Leaf.PublicKey, pair.PrivateKey)
	if err != nil {
		t.Fatal(err)
	}
	renewed := string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}))
	if s := keep("", renewed, "", ""); !strings.HasPrefix(s.PEM, renewed) || strings.Count(s.PEM, "BEGIN CERTIFICATE") != 1 || s.Name != "data.example.com" {
		t.Errorf("the key was the same, and was there: %+v", s)
	}
	alone, _, aloneKey := signed(t, nil)
	if _, p := h.HTTPSOf("", alone, "", ""); p == nil || p.Code != "https_key" {
		t.Errorf("the key kept is of another: %v", p)
	}
	if s := keep("", alone, aloneKey, ""); s.Name != "tabularia.example.com" {
		t.Errorf("not good for the address of before, and it has its own: %+v", s)
	}

	os.WriteFile(h.file(httpsFile), []byte("{"), 0o600)
	if _, err := h.settleHTTPS(nil); codeOf(err) != "https_lost" { // never in clear by itself
		t.Errorf("%v", err)
	}
	if s := keep(InClear, "", "", ""); s.on() {
		t.Error("still encrypted")
	}
	if _, err := os.Stat(h.file(httpsFile)); !os.IsNotExist(err) {
		t.Errorf("the key is still there: %v", err)
	}
}

// One made here opens this computer's address and no other, and cannot sign.
func TestTheCertificateMadeHere(t *testing.T) {
	reachedAt(t, "192.168.1.67")
	s, err := own()
	if err != nil {
		t.Fatal(err)
	}
	c, err := s.leaf()
	if err != nil {
		t.Fatal(err)
	}
	if c.IsCA || c.KeyUsage&x509.KeyUsageCertSign != 0 || c.VerifyHostname("192.168.1.67") != nil || c.VerifyHostname("localhost") != nil || c.VerifyHostname("example.com") == nil {
		t.Errorf("%+v", c)
	}
	if days := c.NotAfter.Sub(c.NotBefore).Hours() / 24; days > 825 {
		t.Errorf("%f days", days)
	}
	for name, want := range map[string]bool{"pc-ada": true, "pc.example.com": true, "ada's mac": false, "-pc": false, "pc_ada": false, "": false} {
		if hostname.MatchString(name) != want {
			t.Errorf("%q: %v", name, !want)
		}
	}

	pair, _ := tls.X509KeyPair([]byte(s.PEM), []byte(s.PEM))
	srv := httptest.NewUnstartedServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	srv.TLS = &tls.Config{Certificates: []tls.Certificate{pair}}
	srv.StartTLS()
	defer srv.Close()
	for want, https := range map[bool]*HTTPS{true: s, false: func() *HTTPS { o, _ := own(); return o }()} {
		client, err := https.client()
		if err != nil {
			t.Fatal(err)
		}
		if err := answersAt(t.Context(), client, srv.URL, 50*time.Millisecond); (err == nil) != want {
			t.Errorf("ours %v: %v", want, err)
		}
	}
}

// A name may be there and lead to the address of before, or to the company's web site.
func TestWhereTheNameLeads(t *testing.T) {
	for name, want := range map[string]bool{"localhost": true, "127.0.0.1": true, "192.0.2.1": false} {
		if leads(t.Context(), name) != want {
			t.Errorf("%s: %v", name, !want)
		}
	}
	if ip := lan(); ip != "" && !leads(t.Context(), ip) {
		t.Errorf("%s is of this computer", ip)
	}
}

// The key reaches the container, and is not in what Docker shows of it.
func TestTheWayInIsEncrypted(t *testing.T) {
	n := withNeighbour(t, awake)
	h := remember(t, State{NodeID: "abc", Network: 8099})
	reachedAt(t, "192.168.1.67")
	was := leads
	t.Cleanup(func() { leads = was })
	known := true
	leads = func(context.Context, string) bool { return known }

	if _, err := shareWith(t, h, &HTTPS{Kind: MadeOwn}); err != nil {
		t.Fatal(err)
	}
	words := n.ran()
	run := strings.Join(words, " ")
	if words[0] != "create" || !strings.Contains(run, "--volume /tls ") || !strings.Contains(run, "--read-only ") || !strings.Contains(run, "\ttls /tls/certificate.pem ") {
		t.Errorf("%s", run)
	}
	if strings.Contains(run+n.said(), "PRIVATE") {
		t.Error("the key is where everybody sees it")
	}
	b, _ := os.ReadFile(filepath.Join(n.dir, "given"))
	files := tar.NewReader(bytes.NewReader(b))
	f, err := files.Next()
	if err != nil || f.Name != "certificate.pem" || f.Mode != 0o400 || f.Uid != 65534 {
		t.Fatalf("%+v %v", f, err)
	}
	given, _ := io.ReadAll(files)
	saved, _ := h.HTTPS()
	if string(given) != saved.PEM {
		t.Error("another certificate")
	}
	s, err := StatusOf(t.Context(), "test", h)
	if err != nil || s.URL != "https://192.168.1.67:8099" || s.Shared.HTTPS != MadeOwn || s.Shared.Until.IsZero() || len(s.Shared.Wrong) > 0 || !slices.Contains(s.Shared.Tell, "ui.share_own") {
		t.Errorf("%+v %+v %v", s, s.Shared, err)
	}

	// asked again nothing changes; with another certificate the container is another
	n.said()
	for range 2 {
		if _, err := shareIt(t, h); err != nil || strings.Contains(n.said(), "create ") {
			t.Errorf("it was made again: %v", err)
		}
	}
	kept, _ := os.ReadFile(h.file(httpsFile))
	os.Remove(h.file(httpsFile))
	if _, err := shareIt(t, h); codeOf(err) != "https_lost" {
		t.Errorf("in clear by itself: %v", err)
	}
	os.WriteFile(h.file(httpsFile), kept, 0o600)
	leaf, _, key := signed(t, func(c *x509.Certificate) { c.NotAfter = time.Now().Add(72 * time.Hour) })
	theirs, p := h.HTTPSOf("", leaf, key, "")
	if p != nil {
		t.Fatal(p)
	}
	if _, err := shareWith(t, h, theirs); err != nil {
		t.Fatal(err)
	}
	n.ran()
	s, _ = StatusOf(t.Context(), "test", h)
	if s.URL != "https://tabularia.example.com:8099" || s.Shared.HTTPS != Company || !slices.Contains(s.Shared.Wrong, "ui.share_ends") || !slices.Contains(s.Shared.Tell, "ui.share_name") {
		t.Errorf("%+v %+v", s, s.Shared)
	}
	known = false // the IT has not done its part yet: whoever is here opens it here
	s, _ = StatusOf(t.Context(), "test", h)
	st, _ := h.State()
	if s.URL != "http://localhost:18080" || Address(t.Context(), "test", st) != s.URL || !slices.Contains(s.Shared.Wrong, "ui.share_astray") {
		t.Errorf("%+v %+v", s, s.Shared)
	}

	// their port was taken meanwhile: nothing is left half made
	if err := engine.Run(t.Context(), UnshareSteps("test", h), func(engine.Event) {}); err != nil {
		t.Fatal(err)
	}
	n.put("busy", "8099")
	if _, err := shareIt(t, h); codeOf(err) != "share_port" {
		t.Errorf("%v", err)
	}
	if _, err := os.Stat(filepath.Join(n.dir, "network")); !os.IsNotExist(err) {
		t.Error("a container was left")
	}
	n.put("busy", "")
	if _, err := shareWith(t, h, &HTTPS{Kind: InClear}); err != nil {
		t.Fatal(err)
	}
	if words := n.ran(); words[0] != "run" || strings.Contains(strings.Join(words, " "), "--volume") {
		t.Errorf("%q", words)
	}
	if s, _ := StatusOf(t.Context(), "test", h); s.URL != "http://192.168.1.67:8099" || s.Shared.HTTPS != "" || !slices.Contains(s.Shared.Tell, "ui.share_plain") {
		t.Errorf("%+v %+v", s, s.Shared)
	}

	shareWith(t, h, &HTTPS{Kind: MadeOwn})
	n.ran()
	if err := engine.Run(t.Context(), RemoveSteps("test", h), func(engine.Event) {}); err != nil {
		t.Fatal(err)
	}
	if left, _ := os.ReadDir(string(h)); len(left) > 0 {
		t.Errorf("left behind: %v", left)
	}
}
