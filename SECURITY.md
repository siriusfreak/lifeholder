# Security policy

lifeholder holds a household's mail, bank data, payslips, identity documents and tax records.
Security reports are taken seriously and handled before any other work.

## Reporting a vulnerability

Report privately through **GitHub Security Advisories**: on the repository page open
**Security → Report a vulnerability** (or go to `/security/advisories/new` under the repository
URL). Only the maintainers see the report.

Please do **not** open a public issue, pull request or discussion for a vulnerability, and do not
post details elsewhere before a fix is released.

A useful report contains:

- the affected version or commit, and the configuration that matters (auth mode, reverse proxy,
  which integrations are enabled);
- what an attacker needs (network position, a household member's login, an MCP token, a crafted
  mail or document) and what they gain;
- steps to reproduce or a proof of concept, using test data only. Never send real personal data,
  tokens or keys; if your own data was exposed, describe it instead of attaching it.

What to expect:

- an acknowledgement within 7 days;
- an assessment and a plan, or questions, within 30 days;
- a fix in a release, a GitHub Security Advisory crediting you (unless you prefer not to be named),
  and a CVE where it applies. Please give us up to 90 days from the report before disclosing it
  yourself; we will agree on a date with you when a fix takes longer or is ready sooner.

This is a volunteer project: there is no bug bounty.

## Supported versions

lifeholder is in early public release. Security fixes go to the `main` branch and into the next
release; only the **latest release** is supported (until the first tagged release, the `main`
branch). Older releases do not receive backports. Keep
your installation up to date (migrations run on start, see
[docs/self-hosting.md](docs/self-hosting.md#upgrades)).

## Scope

lifeholder is self-hosted. The project is responsible for the code in this repository and the
images built from it. The operator of an installation is responsible for everything around it:

- **TLS and the network.** lifeholder serves plain HTTP and expects a reverse proxy in front of it
  that terminates TLS. Who can reach that proxy (LAN, VPN or the internet) is the operator's
  choice. The metrics port must never be exposed.
- **The identity provider.** Users, passwords, MFA, sessions and the OIDC client configuration live
  in the operator's IdP. lifeholder verifies the access token's signature, issuer, audience,
  authorised party, expiry and required role, but cannot make a weak IdP setup safe.
- **Secrets and keys.** Database passwords, `SEAL_KEYS`, S3 credentials, the OAuth client secret,
  the Enable Banking key and LLM API keys are provided by the operator and must be kept out of
  images, logs and version control.
- **Backups.** Database dumps and the blob bucket contain everything; they need the same protection
  as the live system.
- **Third-party services.** The LLM provider, embedding service, Google, Enable Banking and carrier
  APIs process data under their own terms; their security is out of scope.

In scope are, for example: authentication or authorisation bypasses, one household member
reading the other's private records, cross-household access, injection (SQL, prompt injection
that leads to unapproved writes or data exfiltration through the agent or MCP), server-side
request forgery through integrations or webhooks, stored XSS from mail or document content,
weaknesses in sealing or blob encryption, and secrets leaking into logs, metrics or traces.

Out of scope are findings that need an already compromised server, database or IdP, missing
hardening of a third-party component that the operator configures, denial of service by a
logged-in household member against their own installation, and reports from automated scanners
without a demonstrated impact.
