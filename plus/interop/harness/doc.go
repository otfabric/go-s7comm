// SPDX-License-Identifier: MIT

// Package harness tests module plus against the two S7comm-plus servers of
// s7comm-interop, with the fixtures of that repository. Its tests need the build tag
// interop, Docker, a checkout of s7comm-interop and its images; make plus-harness gets
// all of them and runs the tests.
package harness
