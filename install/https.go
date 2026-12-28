package install

import (
	"archive/tar"
	"bytes"
	"cmp"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/hex"
	"encoding/pem"
	"errors"
	"fmt"
	"io/fs"
	"math/big"
	"net"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/JumpAsAService/Tabularia-easy-installer/engine"
)

// The colleagues' connection can be encrypted, with one of two certificates: the company's,
// that their browsers know, or one made here, that they warn about. In clear it stays only
// when nobody asked for one.

// How that connection is.
const (
	InClear = "off"
	MadeOwn = "on"      // with a certificate made here
	Company = "company" // with the company's
)

const (
	httpsFile  = "https.json"
	httpsLabel = "tabularia-installer.https" // on the container: which certificate, until when, for which name
	pemInside  = "certificate.pem"           // in the container, under /tls
)

// HTTPS is the certificate of the colleagues' connection, in a file only its owner can read.
type HTTPS struct {
	Kind string `json:"kind"`
	Name string `json:"name,omitempty"` // of the company's: where the colleagues go
	PEM  string `json:"pem,omitempty"`  // the certificate, those between it and who signed it, its key
}

// HTTPSOf reads what was asked for the connection. Nil: nothing was, and it stays as it is.
// The certificate and the address that are not given are those of before.
func (h Home) HTTPSOf(kind, certificate, key, address string) (*HTTPS, *engine.Problem) {
	given := certificate != "" || key != "" || address != ""
	switch {
	case kind == "" && !given:
		return nil, nil
	case (kind == InClear || kind == MadeOwn) && !given:
		return &HTTPS{Kind: kind}, nil
	case kind != "" && kind != MadeOwn && kind != Company:
		return nil, engine.Fail("https_choice", nil)
	}
	if is, _ := h.HTTPS(); is != nil && is.Kind == Company {
		switch {
		case certificate == "" && key == "":
			certificate = is.PEM
		case key == "": // renewed with the same key, which is the last thing kept
			key = is.PEM[max(0, strings.LastIndex(is.PEM, "-----BEGIN ")):]
		}
		if address == "" {
			if s, p := company(certificate, key, is.Name); p == nil {
				return s, nil
			}
		}
	}
	return company(certificate, key, address)
}

// company takes the certificate as the IT gave it: the files may be two or one, in any order.
func company(certificate, key, address string) (*HTTPS, *engine.Problem) {
	var certs []*x509.Certificate
	var private *pem.Block
	// some editors of Windows begin a file with a mark that is not seen
	for rest := []byte(strings.ReplaceAll(certificate+"\n"+key, "\ufeff", "")); ; {
		var b *pem.Block
		if b, rest = pem.Decode(rest); b == nil {
			break
		}
		switch {
		case b.Type == "CERTIFICATE":
			c, err := x509.ParseCertificate(b.Bytes)
			if err != nil {
				return nil, engine.Fail("https_format", err)
			}
			certs = append(certs, c)
		case b.Type == "ENCRYPTED PRIVATE KEY" || strings.Contains(b.Headers["Proc-Type"], "ENCRYPTED"):
			return nil, engine.Fail("https_locked", nil)
		case strings.HasSuffix(b.Type, "PRIVATE KEY") && private == nil:
			private = b
		}
	}
	switch {
	case len(certs) == 0 && certificate == "":
		return nil, engine.Fail("https_missing", nil)
	case len(certs) == 0:
		return nil, engine.Fail("https_format", nil)
	}
	if private == nil {
		return nil, engine.Fail("https_no_key", nil)
	}
	// the first has to be the one of the key: some give them the other way round
	secret := pem.EncodeToMemory(&pem.Block{Type: private.Type, Bytes: private.Bytes})
	var no error
	mine := slices.IndexFunc(certs, func(c *x509.Certificate) bool {
		_, err := tls.X509KeyPair(pemOf(c), secret)
		no = cmp.Or(no, err)
		return err == nil
	})
	if mine < 0 {
		return nil, engine.Fail("https_key", no)
	}
	leaf := certs[mine]
	if now := time.Now(); now.After(leaf.NotAfter) || now.Before(leaf.NotBefore) {
		return nil, engine.Fail("https_expired", nil, "from", leaf.NotBefore.Format(time.DateOnly), "until", leaf.NotAfter.Format(time.DateOnly))
	}
	name, p := nameIn(leaf, address)
	if p != nil {
		return nil, p
	}
	all := pemOf(leaf)
	for i, c := range certs {
		if i != mine {
			all = append(all, pemOf(c)...)
		}
	}
	return &HTTPS{Kind: Company, Name: name, PEM: string(append(all, secret...))}, nil
}

func pemOf(c *x509.Certificate) []byte {
	return pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: c.Raw})
}

// nameIn is the address the colleagues are to use: the one given, if the certificate is good
// for it, or the only one it has. Among many it is asked: the others are often of a web site.
func nameIn(c *x509.Certificate, address string) (string, *engine.Problem) {
	names := slices.Clone(c.DNSNames)
	if len(names) == 0 {
		for _, ip := range c.IPAddresses {
			names = append(names, ip.String())
		}
	}
	if len(names) == 0 { // a name written in the old way only: no browser reads it any more
		return "", engine.Fail("https_nameless", nil)
	}
	name, list := hostOf(address), strings.Join(names, ", ")
	switch {
	case strings.Contains(name, "*"): // copied from what the certificate is good for: nobody can go there
		return "", engine.Fail("https_which", nil, "names", list)
	case name != "" && c.VerifyHostname(name) != nil:
		return "", engine.Fail("https_address", nil, "names", list)
	case name != "":
		return name, nil
	case len(names) > 1 || strings.Contains(names[0], "*"):
		return "", engine.Fail("https_which", nil, "names", list)
	}
	return strings.ToLower(names[0]), nil
}

// hostOf takes the name out of an address, however it was written.
func hostOf(address string) string {
	address = strings.ToLower(strings.TrimSpace(address))
	if !strings.Contains(address, "://") {
		address = "https://" + address
	}
	u, err := url.Parse(address)
	if err != nil {
		return address // no certificate is good for it
	}
	return strings.TrimSuffix(u.Hostname(), ".")
}

var hostname = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]*[a-z0-9])?(\.[a-z0-9]([a-z0-9-]*[a-z0-9])?)*$`)

// own makes a certificate for this computer. It signs nothing but itself: whoever had its key
// could open no other door with it.
func own() (*HTTPS, error) {
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return nil, err
	}
	serial, err := rand.Int(rand.Reader, new(big.Int).Lsh(big.NewInt(1), 127))
	if err != nil {
		return nil, err
	}
	now := time.Now()
	c := &x509.Certificate{
		SerialNumber: serial, Subject: pkix.Name{CommonName: "Tabularia"},
		NotBefore: now.Add(-24 * time.Hour), NotAfter: now.AddDate(0, 0, 800), // Apple takes none that lasts more than 825 days
		KeyUsage: x509.KeyUsageDigitalSignature, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}, BasicConstraintsValid: true,
		DNSNames: []string{"localhost"}, IPAddresses: []net.IP{net.IPv4(127, 0, 0, 1)},
	}
	if ip := net.ParseIP(lan()); ip != nil {
		c.IPAddresses = append(c.IPAddresses, ip)
	}
	if n, err := os.Hostname(); err == nil && hostname.MatchString(strings.ToLower(n)) && !strings.EqualFold(n, "localhost") {
		c.DNSNames = append(c.DNSNames, strings.ToLower(n))
	}
	der, err := x509.CreateCertificate(rand.Reader, c, c, key.Public(), key)
	if err != nil {
		return nil, err
	}
	secret, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		return nil, err
	}
	all := append(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}), pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: secret})...)
	return &HTTPS{Kind: MadeOwn, PEM: string(all)}, nil
}

// leaf is the certificate that is shown to the browsers.
func (s *HTTPS) leaf() (*x509.Certificate, error) {
	pair, err := tls.X509KeyPair([]byte(s.PEM), []byte(s.PEM))
	if err != nil {
		return nil, err
	}
	return pair.Leaf, nil
}

// good: one made here can go on being used. The colleagues accepted that one: another only
// when it is about to end, or this computer has another address.
func (s *HTTPS) good() bool {
	c, err := s.leaf()
	if err != nil || time.Until(c.NotAfter) < 30*24*time.Hour {
		return false
	}
	ip := lan()
	return ip == "" || c.VerifyHostname(ip) == nil
}

func (s *HTTPS) on() bool { return s != nil && s.Kind != InClear }

// label says on the container which certificate it was given.
func (s *HTTPS) label() string {
	if !s.on() {
		return ""
	}
	sum := sha256.Sum256([]byte(s.PEM))
	until := ""
	if c, err := s.leaf(); err == nil {
		until = c.NotAfter.UTC().Format(time.RFC3339)
	}
	return strings.TrimSpace(hex.EncodeToString(sum[:8]) + " " + until + " " + s.Name)
}

// HTTPS is how the connection was asked for the last time; nil: in clear.
func (h Home) HTTPS() (*HTTPS, error) {
	var s HTTPS
	if err := h.read(httpsFile, &s); errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	} else if err != nil {
		if shut(err) {
			return nil, h.unread(httpsFile, err)
		}
		return nil, engine.Fail("https_lost", err)
	}
	return &s, nil
}

// settleHTTPS keeps what is asked for the connection, or gives what was: with a certificate
// of ours that is good. Nil: nobody ever asked.
func (h Home) settleHTTPS(asked *HTTPS) (*HTTPS, error) {
	is, err := h.HTTPS()
	switch {
	case asked == nil && err != nil:
		return nil, err
	case asked == nil:
		asked = is
	}
	switch {
	case !asked.on():
		if err := os.Remove(h.file(httpsFile)); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return nil, engine.Fail("cannot_write", err, "dir", string(h))
		}
		return asked, nil
	case asked.Kind == MadeOwn && is != nil && is.Kind == MadeOwn && is.good():
		return is, nil
	case asked.Kind == MadeOwn:
		if asked, err = own(); err != nil {
			return nil, engine.Fail("unexpected", err)
		}
	case asked == is:
		return is, nil
	}
	if err := h.write(httpsFile, asked); err != nil {
		return nil, engine.Fail("cannot_write", err, "dir", string(h))
	}
	return asked, nil
}

// packed is the certificate as Docker puts it in a container: only who reads and passes on
// there can read it.
func (s *HTTPS) packed() ([]byte, error) {
	var b bytes.Buffer
	w := tar.NewWriter(&b)
	err := w.WriteHeader(&tar.Header{Name: pemInside, Mode: 0o400, Uid: 65534, Gid: 65534, Size: int64(len(s.PEM)), ModTime: time.Now()})
	_, no := w.Write([]byte(s.PEM))
	return b.Bytes(), errors.Join(err, no, w.Close())
}

// client goes to this computer's own address, and wants to see that certificate there: who
// signed it does not matter from here.
func (s *HTTPS) client() (*http.Client, error) {
	if !s.on() {
		return http.DefaultClient, nil
	}
	c, err := s.leaf()
	if err != nil {
		return nil, err
	}
	return &http.Client{Transport: &http.Transport{TLSClientConfig: &tls.Config{InsecureSkipVerify: true, VerifyConnection: func(is tls.ConnectionState) error {
		if !is.PeerCertificates[0].Equal(c) {
			return fmt.Errorf("another certificate: %s", is.PeerCertificates[0].Subject)
		}
		return nil
	}}}}, nil
}

// leads says whether a name leads to this computer: it may be unknown in the network, or be
// of the address of before. A network that does not answer in time says nothing.
var leads = func(ctx context.Context, name string) bool {
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	found, err := net.DefaultResolver.LookupHost(ctx, name)
	if err != nil {
		var no *net.DNSError
		return !errors.As(err, &no) || !no.IsNotFound
	}
	mine, err := net.InterfaceAddrs()
	return err != nil || slices.ContainsFunc(found, func(at string) bool {
		ip := net.ParseIP(at)
		return ip.IsLoopback() || slices.ContainsFunc(mine, func(a net.Addr) bool {
			n, ok := a.(*net.IPNet)
			return ok && n.IP.Equal(ip)
		})
	})
}
