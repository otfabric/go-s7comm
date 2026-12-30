# ADR 0003: snap7-interop becomes s7comm-interop

- Status: Accepted (maintainer, 2026-12-30)
- Date: 2026-12-30

## Context

The harness is named after one of its references. Snap7 is one adapter in it, and python-snap7 another. A harness that also tests S7commPlus ([ADR 0002](0002-s7commplus-profile.md)) and peers that have nothing to do with Snap7 should carry the name of the protocol family.

The repository was renamed once before: `snap-interop` became `snap7-interop` in v0.3.0 (2026-10-19). What that release did is the pattern for this one, and its result can be checked today:

| What | State on 2026-12-30 | How it was checked |
|---|---|---|
| Images of v0.1.0 and v0.2.0 under the old names `snap-interop-native`, `snap-interop-python` | Still there, 6 tags each, pulled without a login | Registry API of ghcr.io with an anonymous token |
| Images under `snap7-interop-native`, `snap7-interop-python` | 48 tags each, v0.3.0 to v0.9.2, anonymous | Same |
| Own-stack image `snap7-interop-otfabric` | 28 tags, latest version tag v0.27.0, anonymous | Same |
| The digests that go-s7comm pins (v0.9.0) | Both resolve to an index with linux/amd64 and linux/arm64 | Same, by digest |

So a package on GHCR keeps its name and its tags when its repository is renamed. Nothing redirects a package name: an image under a new name is a new package.

### Who uses the harness

Found by searching every checkout of the organisation for the name, not taken from a list:

| Consumer | What it uses | Pin |
|---|---|---|
| go-s7comm | `snap7-interop-native` and `-python` by digest (Makefile, `interop.yml`); `snap7-interop-otfabric:latest` (`self-interop.yml`); 22 vendored fixtures; 39 files name the harness | v0.9.0, while the harness is at v0.9.2 |
| go-otfp | `snap7-interop-native` by digest (`interop/harness_test.go`); `nightly.yml` clones the repository by URL at its head and mounts `fixtures/compiled` | v0.4.2 |
| s7commctl | Nothing: no file names the harness | |
| engineering | Inventory, matrix, dependency graph, scan results, the dashboard group `S7comm` (`tools/admin/collector/groups.ts`), reviews | by name |
| sast-triage | Records that name the harness | by name, history |
| snap7-interop itself | 87 files: workflows, scripts, Makefile, `compose.yaml`, Go module path, Python package, documents | |

The proposal that started this work speaks of two consumers. There are three users of its images and files: go-s7comm, go-otfp, and the harness's own workflow that builds our server. s7commctl is not one.

The website also names the harness. It belongs to the maintainer and is not part of this plan.

## Decision

1. **The repository is renamed, not copied.** History, issues (two are open: #46, #50), releases and stars stay. GitHub redirects the old web and git addresses for as long as no new repository takes the old name. Nobody creates one.
2. **The rename is a release of its own, v0.10.0, with no other change.** The servers, the fixtures, the contract and the pins of the references are those of v0.9.2. Its notes follow the form of v0.3.0: what changed its name, and what did not.
3. **New images get new names, and old ones are left alone.**

   | Until v0.9.2 | From v0.10.0 |
   |---|---|
   | `ghcr.io/otfabric/snap7-interop-native` | `ghcr.io/otfabric/s7comm-interop-native` |
   | `ghcr.io/otfabric/snap7-interop-python` | `ghcr.io/otfabric/s7comm-interop-python` |
   | `ghcr.io/otfabric/snap7-interop-otfabric` | `ghcr.io/otfabric/s7comm-interop-otfabric` |

   No tag is pushed under an old name after the rename, none is moved, and no old image is built again. `snap7-interop-otfabric:latest` stays where it is, at go-s7comm v0.27.0. The old packages stay public and are not deleted.
4. **The adapters keep their names.** `native` and `python` stay the IDs of the adapters, in the results, in `known-differences.tsv` and in the result IDs `fixture.<id>`. Results of old releases can then be compared with new ones case by case. Snap7 stays what it is: a reference, named in `versions.yaml` and in the notices.
5. **The contract does not change in this release.** The `SNAP_INTEROP_*` variables, the directory `/run/snap-interop`, the format string `snap-interop-compiled-fixture`, the ports, the log events and the exit codes stay. v0.3.0 kept them for the same reason: a consumer needs only the new image name. Names for the contract that fit a family of protocols are a question for the contract version that adds S7commPlus (2.0, or 1.2 with both names accepted), not for the rename.
6. **What does change its name:** the Go module path (`github.com/otfabric/s7comm-interop`; it has only internal packages, so nobody imports it), the binaries and local image names, the Compose project, the builder name, the label `snap7-interop.run`, the key in `versions.yaml` if it carries the name, links, badges, `SECURITY.md`, the notices, and the documents. The Python package `snap7_interop_server` keeps its name: it is the adapter for python-snap7.
7. **The suites are named in the contract and the matrix:** classic S7comm, and S7commPlus as a second suite with its own capabilities. An adapter that does not speak S7commPlus is `skip-unsupported` there: not a failure and not a pass. This is text in v0.10.0; the suite itself comes with [ADR 0002](0002-s7commplus-profile.md).
8. **If a new package fails, go forward.** A package that was published wrong gets a fixed v0.10.1. Nothing old is replaced to repair something new.

### Order

Each step has a check, and the next one waits for it.

| # | Step | Who | Check |
|---|---|---|---|
| 1 | Record the baseline at v0.9.2: `make interop` of the harness, the Own stack workflow, and go-s7comm's suite against the v0.9.2 digests, case by case | agent | `results.json` kept; this is what step 7 is compared with |
| 2 | Pull request in the harness, on the old name: every changed name of point 6, v0.10.0 notes as a draft. CI green | agent | `make check`, `make interop`, the tests of the workflows |
| 3 | Rename the repository in the settings of GitHub | **maintainer** | Old URL redirects; `git ls-remote` on both |
| 4 | Look at the three old packages: still public, still linked | **maintainer** (the agent has no `read:packages`) | Anonymous pull of the v0.9.0 digests that go-s7comm pins, and of the v0.4.2 digest that go-otfp pins |
| 5 | Merge the pull request, release v0.10.0 | agent, on the maintainer's word | Three new packages exist |
| 6 | Make the three new packages public and link them to the repository | **maintainer** | Anonymous pull of each on linux/amd64 and linux/arm64 |
| 7 | Run the Own stack workflow; compare all results with step 1 | agent | Every case has the outcome it had, with the same known differences |
| 8 | go-s7comm: new image names and digests, harness v0.10.0, fixtures unchanged, documents. This also closes the distance between its pin (v0.9.0) and the harness | agent | `make interop` 22 of 22 on both peers; Self-interop against the new own image |
| 9 | go-otfp: new image name and digest, clone the new URL | agent | Its interop suite and nightly |
| 10 | engineering: inventory, matrix, dependency graph, dashboard group, SAST list | agent | Its own checks |

Steps 8 to 10 can wait for a release that each of those repositories makes anyway. Until then they work as today, because the old images and the old addresses stay.

### What the maintainer decides

1. The name `s7comm-interop`, and the image names of point 3.
2. That the rename is v0.10.0 and has nothing else in it.
3. Whether the rules of the organisation that list repositories by name (the rule set "Require Go CI", the SAST list) are changed by hand before or after step 3.
4. Whether the contract names of point 5 stay for good, or change with the contract version of the S7commPlus suite.

## Since then

- 2026-12-30: steps 1 to 4 are done. The maintainer renamed the repository; the old address redirects, and the images that go-s7comm and go-otfp pin are pulled without a login.
- Point 2 changed: the maintainer approved v0.10.0 with the client role (contract 1.2) and Snap7 from its official repository in it. Fixtures, adapter names and the server's variables are still those of v0.9.2. Step 7 therefore compares with expected differences: Snap7 has another version.

## Consequences

- Old pins keep working: an image is addressed by a package name and a digest, and both stay.
- A reader of an old release note finds `snap7-interop` in it. Release notes are history and are not edited.
- For a while the organisation has six S7 harness packages, and before long eight with the two of v0.1.0 and v0.2.0. The README of the harness lists which names belong to which releases, as it does today.
- go-otfp's nightly clones the repository by its old address and keeps working through the redirect. A redirect is a convenience of GitHub and no contract, so step 9 is not optional in the long run.

## Alternatives

- **A second repository, or a fork.** Refused: history, issues and releases would be split, and the old name would look alive.
- **Copy the old images to the new names.** Refused: a tag under a new name would say that a release published it, and none did.
- **Keep the name, and add S7commPlus to it.** Possible, and costs nothing now. Refused because the name would then be wrong for a growing part of the harness, and a rename gets more expensive with each consumer.
- **Rename the contract variables in the same release.** Refused for this release: it would turn a change of names into a change that every consumer has to follow at once.
