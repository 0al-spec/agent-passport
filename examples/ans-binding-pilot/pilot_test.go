package pilot

import (
	"bytes"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"io"
	"log"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/agentnameservice/ans-sdk-go/models"
	"github.com/agentnameservice/ans-sdk-go/verify"
)

const (
	agentHost   = "log-processor.example.test"
	agentName   = "ans://v2.1.0." + agentHost
	siblingName = "ans://v2.2.0." + agentHost
	logHost     = "transparency.example.test"
	badgeURL    = "https://" + logHost + "/v1/agents/local-pilot"
)

const passportPayload = `{
  "passport": {
    "apiVersion": "agent-passport.io/v1alpha1",
    "kind": "AgentPassport",
    "metadata": {
      "name": "log-processor-agent",
      "issuer": "InternalCorpCA",
      "uid": "123e4567-e89b-12d3-a456-426614174000",
      "version": "1.0.0",
      "x-ans-name": "` + agentName + `",
      "issueDate": "2025-01-01T00:00:00Z",
      "expiryDate": "2030-01-01T00:00:00Z"
    },
    "spec": {"entity": {"type": "system-agent"}, "capabilities": []}
  }
}`

func TestLocalBinding(t *testing.T) {
	now := time.Date(2026, 11, 29, 0, 0, 0, 0, time.UTC)
	clock := func() time.Time { return now }
	issuerKey, issuerSecret := newKey(t)
	roots, server, client, otherKey, sibling := testPKI(t, now)
	enrolled := enrollment{"InternalCorpCA", "123e4567-e89b-12d3-a456-426614174000", agentName}

	tests := []struct {
		name       string
		peer       *tls.Certificate
		registered *tls.Certificate
		badgeName  string
		status     models.BadgeStatus
		signed     string
		body       string
		revoked    bool
		logOffline bool
		want       string
	}{
		{name: "admit enrolled identity"},
		{name: "reject altered signed field", body: strings.Replace(passportPayload, agentName, siblingName, 1), want: "passport signature"},
		{name: "reject untrusted issuer", signed: strings.Replace(passportPayload, "InternalCorpCA", "OtherCA", 1), want: "passport issuer"},
		{name: "reject unregistered UID", signed: strings.Replace(passportPayload, enrolled.uid, "aaaaaaaa-aaaa-aaaa-aaaa-aaaaaaaaaaaa", 1), want: "operator enrollment"},
		{name: "reject missing ANS claim", signed: strings.Replace(passportPayload, `"`+agentName+`"`, `""`, 1), want: "passport shape"},
		{name: "reject duplicate signed UID", signed: strings.Replace(passportPayload, `"uid":`, `"uid":"ambiguous","uid":`, 1), want: "passport shape"},
		{name: "reject expired passport", signed: strings.Replace(passportPayload, "2030-01-01", "2026-01-01", 1), want: "passport validity"},
		{name: "reject revoked passport", revoked: true, want: "passport revoked"},
		{name: "reject different certificate with same name", peer: &otherKey, want: "ANS badge"},
		{name: "reject another valid ANS version", peer: &sibling, registered: &sibling, badgeName: siblingName, want: "peer ANS name"},
		{name: "reject revoked ANS registration", status: models.BadgeStatusRevoked, want: "ANS badge"},
		{name: "require ACTIVE status", status: models.BadgeStatusWarning, want: "ANS badge"},
		{name: "reject unknown ANS status", status: "UNKNOWN", want: "ANS badge"},
		{name: "reject unavailable transparency log", logOffline: true, want: "ANS badge"},
		{name: "require client certificate", want: "TLS handshake"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			signed, body := tc.signed, tc.body
			if signed == "" {
				signed = passportPayload
			}
			if body == "" {
				body = signed
			}
			registered, badgeName, status := tc.registered, tc.badgeName, tc.status
			if registered == nil {
				registered = &client
			}
			if badgeName == "" {
				badgeName = agentName
			}
			if status == "" {
				status = models.BadgeStatusActive
			}
			verifier := pilotVerifier{
				issuerKey: issuerKey,
				enrolled:  enrolled,
				revoked:   map[[sha256.Size]byte]bool{sha256.Sum256([]byte(signed)): tc.revoked},
				ans:       badgeVerifier(t, badgeName, registered.Certificate[0], status, tc.logOffline),
				now:       clock,
			}
			peer := tc.peer
			if peer == nil && tc.want != "TLS handshake" {
				peer = &client
			}
			runBinding(t, roots, server, peer, clock, verifier, issuerSecret, signed, body, tc.want)
		})
	}
}

func badgeVerifier(t *testing.T, name string, cert []byte, status models.BadgeStatus, logOffline bool) *verify.ClientVerifier {
	t.Helper()
	identity, err := verify.ParseAnsName(name)
	if err != nil {
		t.Fatal(err)
	}
	record, err := verify.ParseAnsBadgeRecord("v=ans-badge1; version=" + identity.Version.String() + "; url=" + badgeURL)
	if err != nil {
		t.Fatal(err)
	}
	badge := &models.Badge{Status: status, SchemaVersion: "V1"}
	badgeEvent := &badge.Payload.Producer.Event
	badgeEvent.ANSName = name
	badgeEvent.Agent = models.AgentInfo{Host: identity.Host, Version: identity.Version.String()}
	badgeEvent.Attestations.IdentityCert = &models.CertAttestationV1{
		Fingerprint: verify.CertFingerprintFromDER(cert).String(),
		Type:        "X509-OV-CLIENT",
	}
	logClient := verify.NewMockTransparencyLogClient()
	if logOffline {
		logClient.WithError(badgeURL, io.ErrUnexpectedEOF)
	} else {
		logClient.WithBadge(badgeURL, badge)
	}
	return verify.NewClientVerifier(
		verify.WithDNSResolver(verify.NewMockDNSResolver().WithRecords(agentHost, []verify.AnsBadgeRecord{*record})),
		verify.WithTlogClient(logClient),
		verify.WithTrustedRADomains([]string{logHost}),
		verify.WithFailurePolicy(verify.FailClosed),
		verify.WithCache(nil),
		verify.WithLogger(slog.New(slog.NewTextHandler(io.Discard, nil))),
	)
}

func runBinding(t *testing.T, roots *x509.CertPool, server tls.Certificate, peer *tls.Certificate,
	clock func() time.Time, verifier pilotVerifier, key ed25519.PrivateKey, signed, body, want string,
) {
	t.Helper()
	endpoint := httptest.NewUnstartedServer(verifier)
	endpoint.Config.ErrorLog = log.New(io.Discard, "", 0)
	endpoint.TLS = &tls.Config{
		MinVersion: tls.VersionTLS13, ClientAuth: tls.RequireAndVerifyClientCert,
		ClientCAs: roots, Certificates: []tls.Certificate{server}, Time: clock,
	}
	endpoint.StartTLS()
	t.Cleanup(endpoint.Close)

	httpClient := endpoint.Client()
	httpClient.Timeout = 5 * time.Second
	transport := httpClient.Transport.(*http.Transport)
	transport.Proxy = nil
	transport.TLSClientConfig = &tls.Config{MinVersion: tls.VersionTLS13, RootCAs: roots, Time: clock}
	if peer != nil {
		transport.TLSClientConfig.Certificates = []tls.Certificate{*peer}
	}
	request, err := http.NewRequestWithContext(t.Context(), http.MethodPost, endpoint.URL, strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	signature := ed25519.Sign(key, signedBytes([]byte(signed)))
	request.Header.Set(signatureHeader, base64.StdEncoding.EncodeToString(signature))
	response, err := httpClient.Do(request)
	if want == "TLS handshake" && err != nil && strings.Contains(err.Error(), "certificate required") {
		return
	}
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	payload, err := io.ReadAll(response.Body)
	if err != nil {
		t.Fatal(err)
	}
	if want == "" && response.StatusCode == http.StatusNoContent {
		return
	}
	if response.StatusCode != http.StatusForbidden || string(bytes.TrimSpace(payload)) != want {
		t.Fatalf("got %d %q, expected admission or denial %q", response.StatusCode, payload, want)
	}
}

func testPKI(t *testing.T, now time.Time) (*x509.CertPool, tls.Certificate, tls.Certificate, tls.Certificate, tls.Certificate) {
	t.Helper()
	validity := x509.Certificate{NotBefore: now.Add(-time.Hour), NotAfter: now.Add(time.Hour)}
	ca := validity
	ca.IsCA, ca.BasicConstraintsValid = true, true
	ca.KeyUsage = x509.KeyUsageCertSign
	root := issue(t, &ca, nil)
	roots := x509.NewCertPool()
	roots.AddCert(root.Leaf)

	server := validity
	server.IPAddresses = []net.IP{net.ParseIP("127.0.0.1")}
	server.ExtKeyUsage = []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}
	server.KeyUsage = x509.KeyUsageDigitalSignature
	client := validity
	client.DNSNames = []string{agentHost}
	client.ExtKeyUsage = []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth}
	client.KeyUsage = x509.KeyUsageDigitalSignature
	client.URIs = []*url.URL{{Scheme: "ans", Host: strings.TrimPrefix(agentName, "ans://")}}
	sibling := client
	sibling.URIs = []*url.URL{{Scheme: "ans", Host: strings.TrimPrefix(siblingName, "ans://")}}

	return roots, issue(t, &server, &root), issue(t, &client, &root), issue(t, &client, &root), issue(t, &sibling, &root)
}

func issue(t *testing.T, template *x509.Certificate, parent *tls.Certificate) tls.Certificate {
	t.Helper()
	publicKey, privateKey := newKey(t)
	issuer, signer := template, privateKey
	if parent != nil {
		issuer, signer = parent.Leaf, parent.PrivateKey.(ed25519.PrivateKey)
	}
	der, err := x509.CreateCertificate(rand.Reader, template, issuer, publicKey, signer)
	if err != nil {
		t.Fatal(err)
	}
	leaf, err := x509.ParseCertificate(der)
	if err != nil {
		t.Fatal(err)
	}
	return tls.Certificate{Certificate: [][]byte{der}, PrivateKey: privateKey, Leaf: leaf}
}

func newKey(t *testing.T) (ed25519.PublicKey, ed25519.PrivateKey) {
	t.Helper()
	publicKey, privateKey, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	return publicKey, privateKey
}
