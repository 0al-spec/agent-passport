# Local Agent Passport and ANS binding pilot

Run from the repository root with Go 1.27 or newer.

```sh
go -C examples/ans-binding-pilot test -v
```

Each case opens an HTTPS connection on loopback with TLS 1.3. The test creates a
CA, server and client certificates, and a separate Passport issuer key in memory.
The server requires a client certificate from that CA. It reads the certificate
from the verified TLS connection and uses the pinned ANS Go SDK to look up the
peer's version and check its ANS name, host and certificate fingerprint against
the badge. The Passport's signed ANS name must match the peer, and the signed
`(issuer, uid, x-ans-name)` must match the operator's enrollment. HTTP `204`
means the binding passed. HTTP `403` reports the failed check. An absent client
certificate fails the TLS handshake. [ANS-6, Method A][ans6] · [Go SDK client verifier][sdk]

## Pilot signing profile

- The POST body consists of the exact UTF-8 JSON bytes of the Passport payload,
  limited to 16 KiB. The fixture uses the `v1alpha1` Passport fields for one
  system agent with an empty capabilities list. The parser rejects duplicate
  or unknown JSON members.
- The test sends one detached Ed25519 signature in
  `X-Pilot-Passport-Signature`, encoded as padded standard Base64. The signed
  bytes are ASCII `agent-passport-ans-local-pilot/v1`, one NUL byte, then the
  body as received. This profile signs the complete body without JSON
  canonicalization and carries the signature outside it. [RFC 8032][ed25519]
- The verifier uses the public key configured for the enrolled issuer and
  checks `issueDate <= now < expiryDate`. A local fixture set indexes revoked
  payloads by SHA-256 of their exact bytes. The test supplies a fixed clock for
  both certificate and Passport validation.
- This profile accepts the exact lowercase, versioned ANS name. The verifier
  requires one matching DNS SAN and URI SAN and fetches an `ACTIVE` badge
  from the configured log on every decision. The SDK badge cache is disabled.

The test uses the Go SDK's in-process DNS and Transparency Log fixtures and its
V1 badge model with one certificate fingerprint. The test's trust in the log
response comes from the fixture. The result covers real TLS and Ed25519
verification, plus the binding logic against that model. Public DNS, an external
ANS registration, and wire interoperability with the ANS-6 V2 badge are outside
this experiment. An ASP Grant would be a subsequent application decision.

The test exercises successful enrollment and rejection of an altered signed
claim, a different issuer or UID, a missing or duplicate claim, an expired or
revoked Passport, a different certificate under the same name, another
registered ANS version, unusable ANS status, an unavailable log, and a missing
client certificate. The fixture keys and signed payloads are generated per run.

[ans6]: https://github.com/agentnameservice/ans-spec/blob/0922b3d40b17a4c9a47727cd78f63e27a26c0e6c/spec/ans-6-agent-authentication.md#6-authenticating-a-caller--method-a-mtls
[sdk]: https://github.com/agentnameservice/ans-sdk-go/blob/a36e0195b2dce5ece80c1c992bc72b686409fa5d/verify/verify.go
[ed25519]: https://www.rfc-editor.org/rfc/rfc8032.html
