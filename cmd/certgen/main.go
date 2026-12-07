// Command certgen creates a local development CA and a server certificate for
// the relay. Not for production use.
package main

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"flag"
	"fmt"
	"math/big"
	"net"
	"os"
	"path/filepath"
	"strings"
	"time"
)

func main() {
	out := flag.String("out", ".", "output directory")
	host := flag.String("host", "127.0.0.1", "server host or IP")
	days := flag.Int("days", 365, "validity in days")
	flag.Parse()

	if err := run(*out, *host, *days); err != nil {
		fmt.Fprintf(os.Stderr, "certgen: %v\n", err)
		os.Exit(1)
	}
}

func run(out, host string, days int) error {
	if strings.TrimSpace(host) == "" {
		return fmt.Errorf("--host must not be empty")
	}
	if days <= 0 {
		return fmt.Errorf("--days must be positive, got %d", days)
	}
	if err := os.MkdirAll(out, 0o755); err != nil {
		return err
	}
	notBefore := time.Now().Add(-time.Hour)
	notAfter := time.Now().AddDate(0, 0, days)

	caKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return err
	}
	caSerial, err := randomSerial()
	if err != nil {
		return err
	}
	caTpl := &x509.Certificate{
		SerialNumber:          caSerial,
		Subject:               pkix.Name{CommonName: "ttypal dev CA"},
		NotBefore:             notBefore,
		NotAfter:              notAfter,
		IsCA:                  true,
		BasicConstraintsValid: true,
		KeyUsage:              x509.KeyUsageCertSign | x509.KeyUsageDigitalSignature,
	}
	caDER, err := x509.CreateCertificate(rand.Reader, caTpl, caTpl, &caKey.PublicKey, caKey)
	if err != nil {
		return err
	}
	caCert, err := x509.ParseCertificate(caDER)
	if err != nil {
		return err
	}
	caKeyDER, err := x509.MarshalECPrivateKey(caKey)
	if err != nil {
		return err
	}

	serverKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return err
	}
	serverSerial, err := randomSerial()
	if err != nil {
		return err
	}
	serverTpl := &x509.Certificate{
		SerialNumber: serverSerial,
		Subject:      pkix.Name{CommonName: host},
		NotBefore:    notBefore,
		NotAfter:     notAfter,
		KeyUsage:     x509.KeyUsageDigitalSignature,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
	}
	if ip := net.ParseIP(host); ip != nil {
		serverTpl.IPAddresses = []net.IP{ip}
	} else {
		serverTpl.DNSNames = []string{host}
	}
	// Always accept localhost during development.
	serverTpl.DNSNames = append(serverTpl.DNSNames, "localhost")
	serverTpl.IPAddresses = append(serverTpl.IPAddresses, net.ParseIP("127.0.0.1"), net.ParseIP("::1"))

	serverDER, err := x509.CreateCertificate(rand.Reader, serverTpl, caCert, &serverKey.PublicKey, caKey)
	if err != nil {
		return err
	}
	keyDER, err := x509.MarshalECPrivateKey(serverKey)
	if err != nil {
		return err
	}

	if err := writePEM(filepath.Join(out, "ca.pem"), "CERTIFICATE", caDER, 0o644); err != nil {
		return err
	}
	// Keep the CA key so a leaf can be re-issued without invalidating every
	// pinned ca_file on the bridges and clients.
	if err := writePEM(filepath.Join(out, "ca.key"), "EC PRIVATE KEY", caKeyDER, 0o600); err != nil {
		return err
	}
	if err := writePEM(filepath.Join(out, "server.crt"), "CERTIFICATE", serverDER, 0o644); err != nil {
		return err
	}
	if err := writePEM(filepath.Join(out, "server.key"), "EC PRIVATE KEY", keyDER, 0o600); err != nil {
		return err
	}
	fmt.Printf("wrote %s/{ca.pem,ca.key,server.crt,server.key}\n", out)
	return nil
}

func randomSerial() (*big.Int, error) {
	limit := new(big.Int).Lsh(big.NewInt(1), 128)
	return rand.Int(rand.Reader, limit)
}

func writePEM(path, blockType string, der []byte, mode os.FileMode) error {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, mode)
	if err != nil {
		return err
	}
	// O_CREATE only applies the mode to a new file: an existing key that was
	// created world-readable must be tightened explicitly.
	if err := f.Chmod(mode); err != nil {
		_ = f.Close()
		return err
	}
	if err := pem.Encode(f, &pem.Block{Type: blockType, Bytes: der}); err != nil {
		_ = f.Close()
		return err
	}
	return f.Close()
}
