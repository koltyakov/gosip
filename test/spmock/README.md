# SharePoint mock (`spmock`)

An in-process emulation of SharePoint and the identity providers gosip authenticates against. The whole test suite (authentication strategies and the Fluent API) runs against it, with no SharePoint environment or network access.

```bash
go test ./... -race -count=1   # or: make test
```

The mock is the default test target, see [test/README.md](../README.md).

## How it works

`spmock.Server` listens on loopback (TLS and plain HTTP) and routes requests by the `Host` header to virtual hosts. Its transport dials every registered host to those listeners, so production code talks real HTTP, TLS and NTLM to the mock without code changes. `Install` (or `Start`) makes the transport the process default, including the go-autorest/adal senders used by the Azure AD strategies (they're routed via a registered `tracing.Tracer`).

Unknown hosts fail with "no such host", like DNS. Loopback addresses aren't redirected.

| Host                                 | Emulates                                                                               |
| ------------------------------------ | -------------------------------------------------------------------------------------- |
| `contoso.sharepoint.com/sites/test`  | SharePoint Online: SAML cookies (`FedAuth`/`rtFa`), ACS and Azure AD bearer tokens       |
| `login.microsoftonline.com`          | User realm, `extSTS.srf` (SAML), Azure AD v1 token and device code endpoints, browser sign in |
| `accounts.accesscontrol.windows.net` | ACS (Add-in only) metadata and token endpoints                                         |
| `adfs.contoso.com`                   | ADFS WS-Trust `usernamemixed`, forms sign in used by Web Application Proxy             |
| `sp-ntlm.contoso.local`              | On-premises NTLM/Negotiate (NTLMv2 responses are verified, connections stay authenticated) |
| `sp-adfs.contoso.local`              | On-premises claims with ADFS (`/_trust/`)                                              |
| `sp-wap.contoso.local`               | Web Application Proxy pre-authentication (`EdgeAccessCookie`)                          |
| `sp-wapadfs.contoso.local`           | WAP in front of an ADFS claims site                                                    |
| `sp-fba.contoso.local`               | Forms based authentication (`authentication.asmx`)                                     |
| `sp-tmg.contoso.local`               | Forefront TMG forms logon (`CookieAuth.dll`)                                           |
| `webhooks.contoso.com`               | Webhook receiver answering subscription validation                                     |

Identity providers validate credentials against a mock directory (`directory.go`): users, add-in and Azure AD app registrations, and an app certificate (`testdata/app.pfx`; client assertions are signature-checked). Sites accept only credentials the mock issued for that host.

Each site is a stateful SharePoint emulator:

- REST (`/_api/`, `engine.go`): the request path is walked segment by segment over an in-memory model (webs, lists, items, folders, files, fields, views, content types, principals, roles, recycle bin, change log, ...). Handlers are registered per node kind in each domain file's `init()` with `onProp`, `onMethod`, `onUpdate` and `onDelete`.
- OData verbose, minimalmetadata and nometadata response formats, `$select`, `$expand`, `$filter`, `$orderby`, `$top`, `$skiptoken` paging, SharePoint error payloads, and form digest validation.
- CSOM (`/_vti_bin/client.svc/ProcessQuery`), including taxonomy.
- `/_api/$metadata` serves SharePoint Online metadata (`testdata/spo-metadata.xml.gz`, trimmed from [sp-metadata](https://github.com/koltyakov/sp-metadata)). `TestMetadataConformance` checks that the emulated entities only use properties and Edm types defined there.

## Using it in tests

Packages opt in from `TestMain` with `helpers.RunMocked`, which starts the mock, writes private configs for every strategy (see `Configs` and `config/samples`) into a temp folder (also used as `TMPDIR` to isolate token caches), and hands their paths to the package:

```go
func TestMain(m *testing.M) {
	os.Exit(h.RunMocked(m, func(srv *spmock.Server, configs map[string]string) {
		cnfgPath = configs["spo-addin"]
	}))
}
```

See [test/README.md](../README.md) for switching between the mock and a live environment (`GOSIP_TEST_ENV`) and selecting the API tests auth config (`GOSIP_TEST_AUTH`). App-only strategies (`spo-addin`, `spo-azurecert`, `spo-azureenv`) have no user email, so `TestWeb/EnsureUser` can't pass with them.
