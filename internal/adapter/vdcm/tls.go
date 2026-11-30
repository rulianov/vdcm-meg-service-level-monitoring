package vdcm

import (
	"crypto/x509"
	"errors"
)

// x509Cert is an alias used in the VerifyPeerCertificate signature.
type x509Cert = x509.Certificate

func certPool(pem []byte) (*x509.CertPool, error) {
	pool := x509.NewCertPool()
	if !pool.AppendCertsFromPEM(pem) {
		return nil, errors.New("vdcm: CA bundle contains no certificates")
	}
	return pool, nil
}
