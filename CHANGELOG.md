# Changelog

## Unreleased

### Security

- Upgraded `github.com/Azure/go-ntlmssp` to v0.1.1. It fixes a panic on malformed NTLM challenges ([GHSA-pjcq-xvwq-hhpj](https://github.com/advisories/GHSA-pjcq-xvwq-hhpj)).
- Upgraded `golang.org/x/crypto` to v0.52.0 and `golang.org/x/net` to v0.55.0.
- Go 1.25 or later is now required. See [Installation](./README.md#installation) for TLS defaults that change with it.

### NTLM authentication

- **Use `DOMAIN\user` or a UPN (`user@contoso.com`)**, or set `domain` together with a bare `username`. The domain now comes from your configuration, not from the server's NTLM challenge. A bare username with no domain is sent with an empty domain, which some servers reject.
- `AuthCnfg.Domain` is now applied to configs built in code, the same way `ReadConfig`/`ParseConfig` already applied it. A username that is already qualified (`DOMAIN\user` or a UPN) is left unchanged.
- **Basic-only endpoints are no longer supported.** Credentials are sent only through the NTLM/Negotiate handshake. If a server offers only Basic authentication, or none, the request now fails with `401 Unauthorized` and no credentials are sent.
- Failed NTLM handshakes, such as a malformed or unsupported server challenge, now return a `401 Unauthorized` response instead of a handshake error.
