package pluginsdk

import (
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"

	"google.golang.org/genproto/googleapis/rpc/errdetails"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

// CertificateFingerprintField is the config field a plugin keeps CertificateTrust.Fingerprint in. Every plugin uses this name, so that a host knows which setting trusts the certificate in a CertificateError.
const CertificateFingerprintField = "certificate_fingerprint"

// CertificateTrust connects a plugin to a server whose certificate no authority vouches for, such as one a server at home made itself. The certificate is trusted by its fingerprint, which a person compares once, and without one the usual checks stay on.
//
//	trust := pluginsdk.CertificateTrust{Product: "Proxmox", Where: "the one Proxmox shows under System, Certificates", Fingerprint: config.Fingerprint}
//	transport := pluginsdk.HTTPTransport(ctx)
//	transport.TLSClientConfig = trust.TLSConfig()
//	...
//	return trust.Explain(err)
type CertificateTrust struct {
	// Product is what the person calls the server.
	Product string
	// Where completes "compare it with", so it is never empty, and says where the person finds the fingerprint on the server itself.
	Where string
	// Fingerprint is the SHA-256 fingerprint the person trusted, or empty. Check it with ParseFingerprint in Validate.
	Fingerprint string
}

// TLSConfig returns the TLS settings for a connection to the server. With a fingerprint they accept exactly that certificate, whatever its name, issuer or dates, and otherwise only one that passes the usual checks. A fingerprint that cannot be read accepts none. Nothing is sent to a server that is not accepted. An HTTP or WebSocket client fills in the server's name itself. net/http uses these settings for an https:// proxy as well, so leave Proxy unset where the server is on the same network.
func (c CertificateTrust) TLSConfig() *tls.Config {
	conf := &tls.Config{MinVersion: tls.VersionTLS12}
	if c.Fingerprint == "" {
		return conf
	}
	want, unreadable := ParseFingerprint(c.Fingerprint)
	// The usual checks give way to a stricter one, which unlike VerifyPeerCertificate also runs on a resumed connection.
	conf.InsecureSkipVerify = true //nolint:gosec // G402: VerifyConnection pins the certificate
	conf.VerifyConnection = func(state tls.ConnectionState) error {
		if unreadable != nil {
			return unreadable
		}
		if len(state.PeerCertificates) == 0 {
			return errors.New("the server showed no certificate")
		}
		if got := fingerprintOf(state.PeerCertificates[0]); got != want {
			return c.refuse(got, true)
		}
		return nil
	}
	return conf
}

// Explain returns a CertificateError when err comes from a certificate that is not trusted, and err itself otherwise.
func (c CertificateTrust) Explain(err error) error {
	var known *CertificateError
	if errors.As(err, &known) {
		return known
	}
	var failed *tls.CertificateVerificationError
	if errors.As(err, &failed) && len(failed.UnverifiedCertificates) > 0 {
		// A connection made without TLSConfig can fail the usual checks although a certificate was trusted.
		return c.refuse(fingerprintOf(failed.UnverifiedCertificates[0]), c.Fingerprint != "")
	}
	return err
}

func (c CertificateTrust) refuse(fingerprint string, changed bool) *CertificateError {
	message := fmt.Sprintf("Marmot can't tell by itself that this is your %s, because its certificate is self-made, expired or for another name. That is normal at home. Its SHA-256 fingerprint is %s. To trust it, compare it with %s, and if they match enter it as the certificate fingerprint", c.Product, fingerprint, c.Where)
	if changed {
		message = fmt.Sprintf("the certificate at this address is not the one you trusted, so Marmot sent nothing to it. Your %s may have a new one, or something else may be answering in its place. The new SHA-256 fingerprint is %s. Compare it with %s, and only if they match enter it as the certificate fingerprint", c.Product, fingerprint, c.Where)
	}
	return &CertificateError{Message: message, Fingerprint: fingerprint, Changed: changed, Product: c.Product, Where: c.Where}
}

// CertificateError says that a server's certificate is not trusted, with the fingerprint of the one it showed. Discover returns it to a host that knows it, which can offer to trust the fingerprint, and an older host sees the message alone. Its gRPC code is Unauthenticated: the server did not prove who it is, and nothing was sent over that connection. The certificate can also change half way, so once a tool has sent a change it reports an unknown outcome in its own words and does not return this error.
type CertificateError struct {
	Message     string
	Fingerprint string
	// Product and Where are those of the CertificateTrust, for a host that offers to trust the certificate in its own words. They are the plugin's words, and either may be empty.
	Product string
	Where   string
	// Changed is true when another certificate was trusted before. That is also what someone between Marmot and the server looks like, so a host warns and never makes it as quick to accept as a first one.
	Changed bool
}

func (e *CertificateError) Error() string {
	if e.Message == "" {
		return "the server's certificate is not trusted"
	}
	return e.Message
}

// certificateReason marks the ErrorInfo a CertificateError travels in, beside managedDomain.
const (
	certificateReason      = "CERTIFICATE_NOT_TRUSTED"
	certificateFingerprint = "fingerprint"
	certificateChanged     = "changed"
	certificateProduct     = "product"
	certificateWhere       = "where"
)

// GRPCStatus lets gRPC carry the fingerprint, also when a plugin or host wraps the error.
func (e *CertificateError) GRPCStatus() *status.Status {
	st := status.New(codes.Unauthenticated, e.Error())
	metadata := map[string]string{certificateFingerprint: e.Fingerprint}
	if e.Changed {
		metadata[certificateChanged] = "true"
	}
	if e.Product != "" {
		metadata[certificateProduct] = e.Product
	}
	if e.Where != "" {
		metadata[certificateWhere] = e.Where
	}
	detailed, err := st.WithDetails(&errdetails.ErrorInfo{Reason: certificateReason, Domain: managedDomain, Metadata: metadata})
	if err != nil {
		return st
	}
	return detailed
}

// certificateFromStatus reads a CertificateError back from a plugin's reply and returns any other error as it is. It goes by the ErrorInfo and not the code, which others use too. One without a proper fingerprint is no use to a host and stays as it is.
func certificateFromStatus(err error) error {
	st, ok := status.FromError(err)
	if !ok {
		return err
	}
	for _, detail := range st.Details() {
		info, isInfo := detail.(*errdetails.ErrorInfo)
		if !isInfo || info.GetReason() != certificateReason || info.GetDomain() != managedDomain {
			continue
		}
		fingerprint, unreadable := ParseFingerprint(info.GetMetadata()[certificateFingerprint])
		if unreadable != nil {
			return err
		}
		metadata := info.GetMetadata()
		return &CertificateError{Message: st.Message(), Fingerprint: fingerprint, Changed: metadata[certificateChanged] == "true", Product: metadata[certificateProduct], Where: metadata[certificateWhere]}
	}
	return err
}

// ParseFingerprint reads a SHA-256 fingerprint in the forms people copy, with or without colons, in either case and with the label openssl prints before it, and returns it in capitals with colons.
func ParseFingerprint(text string) (string, error) {
	if i := strings.LastIndex(text, "="); i >= 0 {
		text = text[i+1:]
	}
	raw, err := hex.DecodeString(strings.NewReplacer(":", "", " ", "", "\t", "", "\n", "", "\r", "").Replace(text))
	switch {
	case err == nil && len(raw) == sha256.Size:
		return formatFingerprint(raw), nil
	case err == nil && len(raw) == 20:
		return "", errors.New("this is a SHA-1 fingerprint, and the SHA-256 one is needed")
	}
	return "", errors.New("a SHA-256 fingerprint is 64 characters from 0 to 9 and A to F, usually with colons between pairs")
}

func fingerprintOf(cert *x509.Certificate) string {
	sum := sha256.Sum256(cert.Raw)
	return formatFingerprint(sum[:])
}

func formatFingerprint(sum []byte) string {
	pairs := make([]string, len(sum))
	for i, b := range sum {
		pairs[i] = fmt.Sprintf("%02X", b)
	}
	return strings.Join(pairs, ":")
}
