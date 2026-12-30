# Release notes of plus

The tags of this module are `plus/vX.Y.Z`. It has its own version, independent of go-s7comm's.

## v0.1.0

**Status:** draft

The first version: a session over TLS, and nothing in it yet. It does not browse, read or write. The module is experimental: its API and behaviour may change in any version.

### Added

- `Dial` and `Open`: COTP connect, the start of TLS, the handshake, creation and setup of the session.
- `Session`: `Info`, `Done`, `Err` and `Close`.
- The certificate of the CPU is checked, with a certificate authority or with pinned digests. `Config.InsecureAcceptAnyCertificate` switches that off.
- Errors for what was observed when a session could not be opened: `ErrTLSNotOffered`, `ErrSessionKey`, `CertificateError`, `RefusedError` and others, with the stage in `OpenError`.

### Known limits

- Not tested with a CPU, and there is no recorded TLS session of one to test with. [README.md](README.md#what-this-rests-on) says what each part rests on.
