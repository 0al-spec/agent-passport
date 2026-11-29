package pilot

import (
	"crypto/ed25519"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	json "encoding/json/v2"
	"errors"
	"io"
	"net/http"
	"time"

	"github.com/agentnameservice/ans-sdk-go/models"
	"github.com/agentnameservice/ans-sdk-go/verify"
)

const (
	signatureDomain = "agent-passport-ans-local-pilot/v1\x00"
	signatureHeader = "X-Pilot-Passport-Signature"
	maxPassportSize = 16 * 1024
)

type enrollment struct {
	issuer  string
	uid     string
	ansName string
}

type passportMetadata struct {
	Name      string    `json:"name"`
	Issuer    string    `json:"issuer"`
	UID       string    `json:"uid"`
	Version   string    `json:"version"`
	ANSName   string    `json:"x-ans-name"`
	IssueDate time.Time `json:"issueDate"`
	ExpiresAt time.Time `json:"expiryDate"`
}

type passportDocument struct {
	Passport struct {
		APIVersion string           `json:"apiVersion"`
		Kind       string           `json:"kind"`
		Metadata   passportMetadata `json:"metadata"`
		Spec       struct {
			Entity struct {
				Type string `json:"type"`
			} `json:"entity"`
			Capabilities []struct{} `json:"capabilities"`
		} `json:"spec"`
	} `json:"passport"`
}

type pilotVerifier struct {
	issuerKey ed25519.PublicKey
	enrolled  enrollment
	revoked   map[[sha256.Size]byte]bool
	ans       *verify.ClientVerifier
	now       func() time.Time
}

func signedBytes(payload []byte) []byte {
	return append([]byte(signatureDomain), payload...)
}

func (v pilotVerifier) passportIdentity(body []byte, signature string) (enrollment, error) {
	if len(signature) != base64.StdEncoding.EncodedLen(ed25519.SignatureSize) {
		return enrollment{}, errors.New("passport signature")
	}
	proof, err := base64.StdEncoding.Strict().DecodeString(signature)
	if err != nil || !ed25519.Verify(v.issuerKey, signedBytes(body), proof) {
		return enrollment{}, errors.New("passport signature")
	}

	var document passportDocument
	if err := json.Unmarshal(body, &document, json.RejectUnknownMembers(true)); err != nil {
		return enrollment{}, errors.New("passport shape")
	}
	passport := document.Passport
	metadata := passport.Metadata
	if passport.APIVersion != "agent-passport.io/v1alpha1" || passport.Kind != "AgentPassport" ||
		metadata.Name == "" || metadata.Version == "" || metadata.UID == "" ||
		metadata.ANSName == "" || passport.Spec.Entity.Type != "system-agent" ||
		passport.Spec.Capabilities == nil || len(passport.Spec.Capabilities) != 0 {
		return enrollment{}, errors.New("passport shape")
	}
	if metadata.Issuer != v.enrolled.issuer {
		return enrollment{}, errors.New("passport issuer")
	}
	now := v.now()
	if metadata.IssueDate.IsZero() || metadata.IssueDate.After(now) || !now.Before(metadata.ExpiresAt) {
		return enrollment{}, errors.New("passport validity")
	}
	if v.revoked[sha256.Sum256(body)] {
		return enrollment{}, errors.New("passport revoked")
	}
	return enrollment{issuer: metadata.Issuer, uid: metadata.UID, ansName: metadata.ANSName}, nil
}

// ANS-6 requires one DNS SAN and one URI SAN that name the same host.
func peerName(cert *x509.Certificate) (string, error) {
	if len(cert.DNSNames) != 1 || len(cert.URIs) != 1 {
		return "", errors.New("certificate names")
	}
	name := cert.URIs[0].String()
	parsed, err := verify.ParseAnsName(name)
	if err != nil {
		return "", errors.New("certificate names")
	}
	host, err := models.NewFqdn(parsed.Host)
	if err != nil || name != "ans://"+parsed.Version.String()+"."+host.String() ||
		cert.DNSNames[0] != host.String() ||
		(cert.Subject.CommonName != "" && cert.Subject.CommonName != host.String()) {
		return "", errors.New("certificate names")
	}
	return name, nil
}

func (v pilotVerifier) verifyBinding(w http.ResponseWriter, request *http.Request) error {
	if request.TLS == nil || len(request.TLS.VerifiedChains) == 0 || len(request.TLS.PeerCertificates) == 0 {
		return errors.New("mTLS required")
	}
	body, err := io.ReadAll(http.MaxBytesReader(w, request.Body, maxPassportSize))
	if err != nil {
		return errors.New("passport body")
	}
	signatures := request.Header.Values(signatureHeader)
	if len(signatures) != 1 {
		return errors.New("passport signature")
	}
	identity, err := v.passportIdentity(body, signatures[0])
	if err != nil {
		return err
	}
	if identity != v.enrolled {
		return errors.New("operator enrollment")
	}
	cert := request.TLS.PeerCertificates[0]
	name, err := peerName(cert)
	if err != nil {
		return err
	}
	outcome := v.ans.Verify(request.Context(), verify.CertIdentityFromX509(cert))
	if outcome.Type != verify.OutcomeVerified || outcome.Badge.Status != models.BadgeStatusActive {
		return errors.New("ANS badge")
	}
	if outcome.Badge.AgentName() != name || name != identity.ansName {
		return errors.New("peer ANS name")
	}
	return nil
}

func (v pilotVerifier) ServeHTTP(w http.ResponseWriter, request *http.Request) {
	if err := v.verifyBinding(w, request); err != nil {
		http.Error(w, err.Error(), http.StatusForbidden)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}
