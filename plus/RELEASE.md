# Release notes of plus

The tags of this module are `plus/vX.Y.Z`. It has its own version, independent of go-s7comm's.

## v0.1.0

**Status:** draft

The first version: a session over TLS, and browsing in it. It does not read or write values. The module is experimental: its API and behaviour may change in any version.

### Added

- `Dial` and `Open`: COTP connect, the start of TLS, the handshake, creation and setup of the session.
- `Session`: `Info`, `Done`, `Err` and `Close`.
- `Session.Browse`: the names, types and settings of data blocks and of the tags in the areas, and the names of the other blocks. What the CPU refuses or this module does not understand is in the result, with the reason in `Err`.
- The certificate of the CPU is checked, with a certificate authority or with pinned digests. `Config.InsecureAcceptAnyCertificate` switches that off.
- Errors for what was observed when a session could not be opened: `ErrTLSNotOffered`, `ErrSessionKey`, `CertificateError`, `RefusedError` and others, with the stage in `OpenError`.

### Known limits

- Not tested with a CPU, and there is no recorded TLS session of one to test with. The types were tested with seven replies of one CPU that another project recorded; whether they came over TLS is not known. [README.md](README.md#what-this-rests-on) says what each part rests on.
- Arrays of function block instances are listed without their dimensions, and the names of user-defined types are not known. Offsets are not in the result: the sources disagree on them.
