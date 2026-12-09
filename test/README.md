# Testing

All tests run against one of two targets, selected with a single switch:

| `GOSIP_TEST_ENV` | Target                                                                                 |
| ---------------- | -------------------------------------------------------------------------------------- |
| `mock` (default) | In-process SharePoint and identity provider mock ([spmock](./spmock/README.md)). No environment, credentials or network needed. |
| `live`           | Real SharePoint environment(s) using your private configs in `./config`                |

```bash
make test        # mock
make test-live   # live, same as GOSIP_TEST_ENV=live go test ./... -count=1 -v
```

The switch works for any target or `go test` command, e.g. `GOSIP_TEST_ENV=live make test-api`. Set it once in a `.env` file in the repository root (git ignored), and remove it or set it to `mock` to switch back:

```bash
# .env
GOSIP_TEST_ENV=live
GOSIP_TEST_AUTH=spo-user
```

## Live configs

Private configs are JSON files in `./config` (git ignored), named after the samples in [config/samples](../config/samples): `./config/private.<name>.json`. The mock generates the same set for its environment, so a test uses the same config name in both modes.

| Name                                                     | Used by                               |
| -------------------------------------------------------- | ------------------------------------- |
| `spo-user`, `spo-adfs`                                   | `auth/saml`                           |
| `spo-addin`                                              | `auth/addin`                          |
| `spo-azurecert`, `spo-azurecreds`, `spo-azureenv`, `spo-device` | `auth/azure*`, `auth/device`   |
| `ondemand`, `anon`                                       | `auth/ondemand`, `auth/anon`          |
| `onprem-ntlm`, `onprem-adfs`, `onprem-wap`, `onprem-wap-adfs`, `onprem-fba`, `onprem-tmg` | `auth/ntlm`, `auth/adfs`, `auth/fba`, `auth/tmg` |

In live mode, auth tests skip strategies without a config, so provide only what you have. Encode secrets with [cpass](../cmd/cpass/README.md).

## API tests

API tests (`./api`) authenticate with the config named by `GOSIP_TEST_AUTH`:

- mock: `spo-user` by default, any name above except `ondemand`. `make test-api-matrix` runs the API tests through every user context strategy.
- live: `./config/private.<GOSIP_TEST_AUTH>.json`. When `GOSIP_TEST_AUTH` isn't set, the legacy `./config/integration/private.spo.json` (or `private.2013.json` with `SPAUTH_ENVCODE=2013`) is used.

Other variables (live mode):

- `SPAUTH_ENVCODE`: `spo` (default) or `2013`, makes tests skip features the platform doesn't support.
- `SPAPI_HEAVY_TESTS=true`: enables slow tests, e.g. sub web provisioning (always on with the mock).
- `GOSIP_TESTS_WEBHOOKS_URL`: a public webhook receiver for list subscription tests (the mock provides its own).

## Browser tests

`GOSIP_BROWSER_TESTS=true` runs the on-demand (`auth/ondemand`) sign in in a real headless Chrome against the mock. It's off by default because it starts Chrome processes.
