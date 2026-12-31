# Release notes of plus

The tags of this module are `plus/vX.Y.Z`. It has its own version, independent of go-s7comm's.

## v0.1.0

**Status:** draft

The first version: a session over TLS, browsing in it, and reading values by name. It does not write values. The module is experimental: its API and behaviour may change in any version.

### Added

- `Dial` and `Open`: COTP connect, the start of TLS, the handshake, creation and setup of the session.
- `Session`: `Info`, `Done`, `Err` and `Close`.
- `Session.Browse`: the names, types and settings of data blocks and of the tags in the areas, and the names of the other blocks. What the CPU refuses or this module does not understand is in the result, with the reason in `Err`.
- `Program.Variable` and `Session.Read`: values of data blocks by name, several in one call, with a value or an error for each. `Value` gives one as its Go type. The type in the reply has to be that of the variable; nothing is converted. After the values, `Read` compares the names and types with those that `Browse` found, and drops a value whose variable is not the same any more (`ErrStale`): a best-effort consistency check.
- An example of polling, `poll` in `example_poll_test.go`: rounds of `Read` at an interval, one at a time, with those that were left out counted. It is code to copy, and no function of the module. The README has what a round costs.
- The certificate of the CPU is checked, with a certificate authority or with pinned digests. `Config.InsecureAcceptAnyCertificate` switches that off.
- Errors for what was observed when a session could not be opened: `ErrTLSNotOffered`, `ErrSessionKey`, `CertificateError`, `RefusedError` and others, with the stage in `OpenError`.

### Known limits

- Not validated with a real controller, and there is no recording of a whole TLS session of one to test with.
- Recorded replies of CPUs, by the word of the projects that published them: seven for browsing, of one CPU, TLS not known; nine for reading, of four CPUs, four of them said to be over TLS. The values of most data types are in none of them.
- Interoperability was tested with a simulator only, the test server of s7commplus-python. [README.md](README.md#what-this-rests-on) says what each part rests on.
- Tags of the areas are not read, nor structures, `DTL`, texts in arrays, and arrays of more than one dimension or of eight-octet and variable-length elements as a whole; their members and elements are. The values of one `Read` are not of one moment.
- The check for a changed program is no atomic guarantee. When the program is changed after `Browse` and changed back before the CPU has answered the last request of the check on the way to a variable, also while the check is under way, `Read` gives a wrong value with no error. The same holds when a CPU describes another program than the one that it runs.
- Arrays of function block instances are listed without their dimensions, and the names of user-defined types are not known. Offsets are not in the result: the sources disagree on them.
