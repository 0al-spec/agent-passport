# Binding an Agent Passport to an ANS identity

**Status** · Proposal for discussion, 28 November 2026

An application receives a connection from a log processor and a Passport that
declares `process_logs`. How can it tell that the Passport describes the caller?
This proposal adds one optional field for an Agent Name Service (ANS) name.
The Passport issuer signs the association, the caller proves possession of the
corresponding ANS identity key, and the verifier checks that it trusts this
issuer to make that association. The result identifies a peer. A 0AL runtime
still enforces the workload's resource and sandbox policy, and the application
decides whether to authorize each action.

On 10 November 2026 the Linux Foundation welcomed ANS as a project. Its seven
specifications cover identity anchors, registration, versioned names, DNS
publication, transparency, monitoring, and peer authentication. AGNTCY Directory
v1.8.0 already verifies ANS identity claims for Directory records using
operator-configured transparency logs. A Directory record can therefore help
locate a candidate. The application still needs evidence about the caller on
its own connection. [Linux Foundation announcement][lf] · [ANS specifications][ans] · [AGNTCY Directory release][dir]

## The Passport claim

The following metadata excerpt extends the repository's log processor example.
Only `x-ans-name` is new. Its value is one complete ANS-2 name, including the
registered version. The example domain is illustrative. [Example Passport][example] · [ANS-2 versioned naming][ans2]

```yaml
passport:
  metadata:
    uid: "123e4567-e89b-12d3-a456-426614174000"
    issuer: "InternalCorpCA"
    version: "1.0.0"
    x-ans-name: "ans://v2.1.0.log-processor.example.com"
```

`uid` identifies the agent within the Passport model. `metadata.version`
identifies the revision of the Passport definition. The `v2.1.0` in the ANS
name selects a registration and can advance independently. The Passport
signing key belongs to the issuer. The ANS Identity Certificate identifies
the caller. Each key has its own trust configuration and rotation schedule.

Ordinary `agent-passport validate` applies the existing v1alpha1 rules and
ignores unknown fields. It checks signature syntax. A consumer that requires
an ANS binding selects that policy before reading the Passport, so removing
the field cannot downgrade verification. Local-only agents can continue to
use Passports without an ANS registration. [Passport extensibility][passport] · [Validator capabilities][cli]

## How a verifier would establish the binding

The first pilot would authenticate an **incoming caller** using end-to-end mTLS
and the online badge tier of ANS-6. This gives the pilot one certificate role,
one proof-of-possession method, and one source of current ANS status to test.
The verifier would perform the following checks. [ANS-6 caller authentication][ans6]

1. **Verify the Passport.** Use a trusted Passport verification profile to
   verify the issuer signature over the content, including `uid` and
   `x-ans-name`. Check the validity period and the issuer's revocation status
   for that Passport. Reject ambiguous input such as duplicate keys. A
   prerequisite is a specified signed payload, issuer key resolution and
   Passport revocation policy. The repository tracks that work in Phase 3.
   [Agent Passport workplan][workplan]
2. **Check who may bind the names.** Match the verified issuer, UID and full
   ANS name against an operator-approved enrollment for that exact tuple.
   Keep enrollment and trust anchors outside the supplied Passport and
   Directory record. This prevents another trusted issuer from attaching its
   own agent's Passport to the log processor's public name.
3. **Authenticate the live peer.** Verify the client certificate chain to the
   configured ANS registration authority and the caller's mTLS proof. Follow
   ANS-6 §6.2 for the exact version and a trusted transparency log. Match the
   certificate's URI SAN to the signed Passport name and the badge name, the
   DNS SAN to the registered host, and the certificate fingerprint to a
   current identity-certificate entry. A sibling version requires its own
   enrollment. A server-only registration cannot satisfy this caller profile.
4. **Check current status before use.** For the pilot, require a fresh
   `ACTIVE` badge. This is a stricter local policy than ANS-6. Reject revoked,
   expired, or mismatched evidence. Treat an unavailable log, stale badge, or
   unknown status as indeterminate and withhold admission. On certificate
   rotation, verify the certificate actually presented against the current
   badge set, including any legitimate overlap. The pilot can fetch a fresh
   badge at each decision to avoid defining a separate cache policy.

At that point the verifier can associate this connection with the enrolled
Passport subject. Several processes can share a key. A deployment that needs
to identify a particular executable also needs a workload integrity or
attestation check. If the application grants only `process_logs`, it denies a
request to delete archived logs even on this authenticated connection.

## Micro-example: matching an enrolled identity

This executable Python example isolates the final matching decision. The two
inputs stand for facts returned by trusted verification of the Passport and
the ANS-6 mTLS connection. The enrollment is operator configuration. The
values are fixtures: no Passport signature, certificate, transparency log, or
status is checked by this example. A real verifier supplies these facts only
after all checks in the preceding section succeed for the current connection.

```python
from dataclasses import dataclass, replace


@dataclass(frozen=True)
class VerifiedPassport:
    issuer: str
    uid: str
    ans_name: str


@dataclass(frozen=True)
class VerifiedPeer:
    ans_name: str


def matches_enrollment(passport, peer, enrolled):
    identity = (passport.issuer, passport.uid, passport.ans_name)
    return identity in enrolled and passport.ans_name == peer.ans_name


passport = VerifiedPassport(
    issuer="InternalCorpCA",
    uid="123e4567-e89b-12d3-a456-426614174000",
    ans_name="ans://v2.1.0.log-processor.example.com",
)
peer = VerifiedPeer(ans_name="ans://v2.1.0.log-processor.example.com")
enrolled = {
    ("InternalCorpCA", "123e4567-e89b-12d3-a456-426614174000",
     "ans://v2.1.0.log-processor.example.com"),
}

cases = [
    ("matching identity", passport, peer, enrolled, True),
    ("different issuer", replace(passport, issuer="OtherCA"), peer, enrolled, False),
    ("different UID", replace(passport, uid="another-agent"), peer, enrolled, False),
    ("different ANS version", passport,
     replace(peer, ans_name="ans://v2.2.0.log-processor.example.com"), enrolled, False),
    ("missing enrollment", passport, peer, set(), False),
]
for label, candidate, caller, registrations, expected in cases:
    result = matches_enrollment(candidate, caller, registrations)
    if result != expected:
        raise AssertionError(f"{label}: expected {expected}, got {result}")
    print(f"{label}: {result}")
```

Copy the block to a file and run it with Python 3. The output is `True` for
the matching identity and `False` for each other case. These exact string
comparisons assume the selected verification profile has already defined and
applied the ANS name comparison rules. A successful match provides identity
binding for the current connection, subject to the preceding verification
steps. Action authorization remains a separate application decision.

## Delegation and context provenance in Agent Surface Protocol

In the GAIA presentation at IETF 127, slides 12–13 describe discovery, A2A/MCP
and the AGNTCY components. Slide 14 raises *Verifiable Delegation* and
*Semantic Context Propagation* as open research questions. The following are
points of comparison with the Agent Surface Protocol (ASP) draft. [GAIA slides, p. 14][gaia]

| Question | What an ASP deployment could verify | What remains open |
| --- | --- | --- |
| Who may act for whom? | An application verifies the current Agent Grant for the delegate and the requested action. A child Grant names its parent, narrows or preserves its authority, and follows the parent's revocation. | How independently administered applications would recognize a delegation chain across their trust domains. |
| Where did this action's context come from? | An action receipt binds the Grant, input hash, policy decision and result. A Data Exposure Contract describes which application data may reach the delegate. | How a downstream party would verify the origin and transformations of context supplied by other agents before it reached the application. A trace ID alone only correlates events. |

An ASP pilot could reuse its Minimal Agent Passport profile and existing
`delegate.identity_evidence` envelope. It would need an explicitly selected
verification profile covering the new binding, freshness, key rotation and
status. The artifact digest still covers the complete Passport. The Grant
binds the verified envelope. A rotation that changes its key-binding value
requires a new Grant. Live badge responses stay with the verifier.
An ANS name alone cannot issue a Grant or attest to an action's effect.
[ASP identity evidence and Passport profile][asp-id] · [Subdelegation][asp-child] · [Action receipts][asp-receipts] · [Data Exposure Contract][asp-data]

The experimental TypeScript SDK's Hello consumer demonstrates how an
identity-evidence envelope is included in both a semantic Grant request and a
selected Grant. Its offline validators check representation and exact equality
against independently supplied host expectations. The verifier remains
responsible for deriving those expectations from authenticated evidence.
The separate SpecSpace experiment demonstrates an issuer signature check and
an agent key challenge with a local identity format. It provides a useful
comparison for a future ANS adapter. [SDK Hello consumer][sdk-hello] · [SDK request–Grant composition][sdk-compose] · [SpecSpace experiment][specspace-example]

## How to evaluate the proposal

The [local binding pilot][local-pilot] exercises the signed claim, enrollment
and a real loopback mTLS connection with a fixed clock and test trust roots.
It uses the ANS Go SDK with in-process DNS and Transparency Log fixtures. The
pilot's narrow signing profile and observed scope are documented with the
example. The following cases describe the intended production verifier.

| Fixture | Expected result |
| --- | --- |
| Enrolled issuer and UID, signed name, matching mTLS peer, fresh active badge | Peer binding succeeds. An action outside the Grant is still denied. |
| Valid Directory claim, but the caller presents no Identity Certificate or presents a sibling version | Caller binding fails. |
| Valid Passport and valid peer, but no enrollment for their tuple, or the signed name was altered | Binding fails at enrollment or signature verification, respectively. |
| Revoked Passport or revoked ANS registration | Binding fails even if the other identity is current. |
| Required lookup times out or the only badge is stale | Decision is indeterminate. No action proceeds under this profile. |
| Passport omits the extension | Ordinary offline validation still works. A consumer requiring this profile rejects the missing claim. |

The review decision is whether one signed name and operator-managed enrollment
are sufficient for a first pilot. If adopted, the next step is to specify the
Passport verification profile and publish positive and negative vectors before
adding a resolver or advertising ASP interoperability.

[lf]: https://www.linuxfoundation.org/press/linux-foundation-welcomes-agent-name-service-to-bring-verifiable-identity-and-discovery-to-ai-agents
[ans]: https://github.com/agentnameservice/ans-spec/tree/0922b3d40b17a4c9a47727cd78f63e27a26c0e6c/spec
[ans2]: https://github.com/agentnameservice/ans-spec/blob/0922b3d40b17a4c9a47727cd78f63e27a26c0e6c/spec/ans-2-versioned-naming.md
[ans6]: https://github.com/agentnameservice/ans-spec/blob/0922b3d40b17a4c9a47727cd78f63e27a26c0e6c/spec/ans-6-agent-authentication.md
[dir]: https://github.com/agntcy/dir/releases/tag/v1.8.0
[example]: ../examples/log-processor.passport.yaml
[passport]: agent-passport.md#8-extensibility
[cli]: ../README.md#cli-validator
[workplan]: ../SPECS/Workplan.md#phase-3-cryptographic-verification-and-trust
[gaia]: https://datatracker.ietf.org/meeting/127/materials/slides-127-gaia-libp2p-agntcy-networking-the-internet-of-agents-00#page=14
[asp-id]: https://github.com/0al-spec/agent-surface/blob/834003bcb0a37748725d366d675f48cb94541239/drafts/modules/authorization.md#pluggable-agent-identity-evidence-profile
[asp-child]: https://github.com/0al-spec/agent-surface/blob/834003bcb0a37748725d366d675f48cb94541239/drafts/modules/authorization.md#subdelegation
[asp-receipts]: https://github.com/0al-spec/agent-surface/blob/834003bcb0a37748725d366d675f48cb94541239/drafts/modules/evidence.md#receipt-requirements
[asp-data]: https://github.com/0al-spec/agent-surface/blob/834003bcb0a37748725d366d675f48cb94541239/drafts/modules/privacy.md#data-exposure-contract
[sdk-hello]: https://github.com/0al-spec/agent-surface-js/blob/f279751f674f48e438b8692813633f1158c5ee19/examples/consumers/hello/README.md
[sdk-compose]: https://github.com/0al-spec/agent-surface-js/blob/f279751f674f48e438b8692813633f1158c5ee19/docs/offline-request-grant-composition.md
[specspace-example]: https://github.com/0al-spec/agent-surface/blob/834003bcb0a37748725d366d675f48cb94541239/reference/adoption/contextbuilder/https-draft.md
[local-pilot]: ../examples/ans-binding-pilot/README.md
