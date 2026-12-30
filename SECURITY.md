# Security

Before deploying, review the [trust model, runtime permissions and roles](docs/guide/security.md). Use a separate viewer device for monitoring. Keep the controller on a private network. Protect device keys, recovery material and backups.

## Report a security issue

Do not post exploit details, private logs or credentials in a public issue. Use **Report a vulnerability** on the [repository security page](https://github.com/kodykebab/firekeeper/security) if available. Otherwise request a private contact from the maintainer without disclosing the issue.

In private, include the affected version, runtime, required access, impact and minimal steps to reproduce with disposable data. Remove secrets and private identifiers.

If a device key is exposed, revoke the device from another admin device. Rotate exposed app credentials at their source.
