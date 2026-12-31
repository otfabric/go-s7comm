# Release notes of plus

The tags of this module are `plus/vX.Y.Z`. It has its own version, independent of go-s7comm's.

## v0.1.0

**Status:** draft

The first version: a session over TLS, browsing in it, and reading values by name. It does not write values. The module is experimental: its API and behaviour may change in any version.

### Added

- `Dial` and `Open`: COTP connect, the start of TLS, the handshake, creation and setup of the session.
- `Session`: `Info`, `Done`, `Err` and `Close`.
- `Session.Browse`: the names, types and settings of data blocks and of the tags in the areas, and the names of the other blocks. What the CPU refuses or this module does not understand is in the result, with the reason in `Err`.
- `Program.Variable` and `Session.Read`: values of data blocks by name, several in one call, with a value or an error for each. `Value` gives one as its Go type. The type in the reply has to be that of the variable; nothing is converted. After the values, `Read` compares the names and types with those that `Browse` found, and drops a value whose variable is not the same any more (`ErrStale`).
- The certificate of the CPU is checked, with a certificate authority or with pinned digests. `Config.InsecureAcceptAnyCertificate` switches that off.
- Errors for what was observed when a session could not be opened: `ErrTLSNotOffered`, `ErrSessionKey`, `CertificateError`, `RefusedError` and others, with the stage in `OpenError`.

### Known limits

- Not tested with a CPU, and there is no recording of a whole TLS session of one to test with. The types were tested with seven replies of one CPU that another project recorded; whether they came over TLS is not known. Reading was tested with nine recorded replies, four of them said to be from a session over TLS. The values of most data types were never seen in a reply of a CPU. [README.md](README.md#what-this-rests-on) says what each part rests on.
- Tags of the areas are not read, nor structures, `DTL`, texts in arrays, and arrays of more than one dimension or of eight-octet and variable-length elements as a whole; their members and elements are. The values of one `Read` are not of one moment.
- A program that was changed between `Browse` and `Read`, and changed back before `Read` compares, is not noticed.
- Arrays of function block instances are listed without their dimensions, and the names of user-defined types are not known. Offsets are not in the result: the sources disagree on them.
