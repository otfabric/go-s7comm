# Architecture decision records

One file per decision that is hard to reverse, numbered in order. The maintainer accepts a record; code that depends on one waits for that. An accepted record is not edited, except for its status: a later record replaces it.

| ADR | Decision | Status |
|---|---|---|
| [0001](0001-project-model.md) | A project model that is read offline from engineering sources, says for each value how its place is known, and gives no place to a data block with optimized access | Accepted |
| [0002](0002-s7commplus-profile.md) | S7commPlus: a first profile over TLS only, own code in a module of its own, and no session-key support | Accepted. Login with a password deferred on 2026-12-31. Question 5 (AGPL-3.0 server in the harness) answered on 2027-01-01: yes, as a container; whether an image is published is open |
| [0003](0003-harness-rename.md) | snap7-interop becomes s7comm-interop: a rename with a release of its own, new image names, and every old image left where it is | Accepted |
| [0004](0004-writes-from-generated-code.md) | Generated code writes only listed values of data blocks that carry a marker of their layout, checked before each write, with an authorization by the program for each | Accepted |
| [0005](0005-digital-twin.md) | A simulated controller from an export: its data blocks with their start values, behaviour in steps, faults by name, a command and an image. Strict where the export is not understood, and no claim about a CPU | Accepted |
| [0006](0006-s7commplus-writes.md) | Writes by name in module plus: listed values only, of data blocks that the project export calls no safety block and that carry a marker of it, both checked by this library; a permission for each write | Accepted |
| [0007](0007-s7commplus-login.md) | Login to a CPU in module plus: what is known, and a design. The older form is undecided | Proposed, and not for acceptance now |
