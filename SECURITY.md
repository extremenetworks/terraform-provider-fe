# Security

Do not open a public issue for a security problem. Report vulnerabilities to Extreme Networks PSIRT at psirt@extremenetworks.com.

The provider handles device credentials and API tokens. Contributors must keep them out of logs, error messages, examples, tests and state-like fixtures.

## Sensitive data

- Credentials and tokens: only in the provider settings or `FE_*` variables, never in examples, tests or fixtures. The
  client masks every token in errors and debug logs, does not show the device's answer to the login if it contains the
  password. The password is sent only at login, so it is not looked for in other text: masking it there would show which characters of a known API path or device message it matches.
- Terraform state: the provider settings are not stored in it, but resource values are, including the `fe_autosense`
  authentication keys in clear text. The [provider documentation](docs/index.md#sensitive-data-in-state) says how to
  protect state: an encrypted remote backend with restricted access, keys from sensitive variables, and `ca_cert`
  instead of `insecure = true`.
