# Release notes of plus

The tags of this module are `plus/vX.Y.Z`. It has its own version, independent of go-s7comm's.

## v0.1.0

**Status:** draft

The first version: a session over TLS, browsing in it, reading values by name, and the access level that the CPU advertises. It does not write values, and does not log in. The module is experimental: its API and behaviour may change in any version.

### Added

- `Dial` and `Open`: COTP connect, the start of TLS, the handshake, creation and setup of the session.
- `Session`: `Info`, `Done`, `Err` and `Close`.
- `Session.Browse`: the names, types and settings of data blocks and of the tags in the areas, and the names of the other blocks. What the CPU refuses or this module does not understand is in the result, with the reason in `Err`.
- `Program.Variable` and `Session.Read`: values of data blocks by name, several in one call, with a value or an error for each. `Value` gives one as its Go type. The type in the reply has to be that of the variable; nothing is converted. After the values, `Read` compares the names and types with those that `Browse` found, and drops a value whose variable is not the same any more (`ErrStale`): a best-effort consistency check.
- `Session.Access`: the access level that the CPU advertises for the session, as `AccessFull`, `AccessRead`, `AccessHMI`, `AccessNone`, or `AccessUnknown` with the number for any other one, 0 included. `ErrNoAccessLevel` when the CPU does not say. It is apart from `Info`, which is about the connection.
- `ErrAuthenticationRequired`, from `Browse` and `Read`, when the CPU refused, gave no good type or value beside it, and advertises `AccessNone`. It is beside the `RefusedError` of each refused item, takes the place of no other error, and results come with it.
- `Program.ListedBlocks` and `Program.ListedTags`: whether the CPU listed none, a part of what was asked for is refused or not understood, with each part, or all that it listed is there. `ErrEmptyProgram` from `Browse` when it lists no block and shows no tag.
- An example of polling, `poll` in `example_poll_test.go`: rounds of `Read` at an interval, one at a time, with those that were left out counted. It is code to copy, and no function of the module. The README has what a round costs.
- An example that reads by the names of a TIA Portal project, in `examples/project`: it compares the names, data types, limits and lengths with what `Browse` found, and says so when not enough is known to compare. It is a module of its own that is not released, and code to copy.
- The names of the data types are those that package `project` of go-s7comm uses. The type that STEP 7 also calls Date_And_LTime is `LDT`.
- The certificate of the CPU is checked, with a certificate authority or with pinned digests. `Config.InsecureAcceptAnyCertificate` switches that off, and `Info.CertificateChecked` says so.
- Errors for what was observed when a session could not be opened: `ErrTLSNotOffered`, `ErrSessionKey`, `CertificateError`, `RefusedError` and others, with the stage in `OpenError`.

### Known limits

- Not validated with a real controller, and there is no recording of a whole TLS session of one to test with.
- Recorded replies of CPUs, by the word of the projects that published them: seven for browsing, of one CPU, TLS not known; nine for reading, of four CPUs, four of them said to be over TLS. The values of most data types are in none of them. For the access level two, of two CPUs, in sessions with a session key.
- Interoperability was tested with a simulator only, the test server of s7commplus-python. [README.md](README.md#what-this-rests-on) says what each part rests on.
- A CPU that lists no block and shows tags gives a `Program` with `ListingEmpty` for the blocks and without an error: it may have none, or hide them.
- There is no login: password authentication is deferred until there is enough evidence ([ACCESS.md](ACCESS.md)). The access level is what the CPU says and is not verified.
- Tags of the areas are not read, nor structures, `DTL`, texts in arrays, and arrays of more than one dimension or of eight-octet and variable-length elements as a whole; their members and elements are. The values of one `Read` are not of one moment.
- The check for a changed program is no atomic guarantee. When the program is changed after `Browse` and changed back before the CPU has answered the last request of the check on the way to a variable, also while the check is under way, `Read` gives a wrong value with no error. The same holds when a CPU describes another program than the one that it runs.
- Arrays of function block instances are listed without their dimensions, and the names of user-defined types are not known. Offsets are not in the result: the sources disagree on them.
