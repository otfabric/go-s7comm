# ADR 0007: Login to a CPU in module plus

- Status: Proposed. **Not for acceptance now.** It keeps the evidence and a design for a review of its own, and nothing is built from it
- Date: 2027-01-02

## Context

[ADR 0002](0002-s7commplus-profile.md) (decision 4) deferred the login until there is enough evidence. On 2027-01-02 the maintainer put it on the roadmap as slice 7, with credentials that the user supplies, and decided that [writes](0006-s7commplus-writes.md) come first. The two were one draft, and are two records since. **Accepting ADR 0006 decides nothing here.**

The maintainer on the older form, the same day: its acceptance is deferred until the login design is reviewed separately. An explicit choice and a checked certificate "do not eliminate every risk associated with legacy authentication", and there should be no automatic downgrade or fallback.

Until then a CPU that wants a login refuses, and `plus` says so. It tries nothing else.

*Recorded*, *reported* and the short names of the sources mean what they mean in [ADR 0006](0006-s7commplus-writes.md#kinds-of-evidence). **Nobody in this project has tried a login on a CPU.**

### What is known

[plus/ACCESS.md](../../plus/ACCESS.md) has the table of 2026-12-31. Both forms answer a challenge of 20 octets (attribute 303), and differ in the answer:

| | Older form | Newer form |
|---|---|---|
| The answer | SHA-1 of the password, XOR the challenge, to attribute 304. No user name | A structure, encrypted with AES-256-CBC, to attribute 1846. The key is made from a secret that both ends of this TLS session can export (label `EXPERIMENTAL_OMS`). Inside is the SHA-1 of the password, or, with a user name, the password itself |
| Needs key material of Siemens | no | no |
| Who sees the exchange inside TLS | can guess the password offline. Can also answer any later challenge with the SHA-1, without guessing | cannot read the answer without the secret of the session |
| Who was accepted as the CPU | has the same | can decrypt the answer, and has the SHA-1 or the password |

All of this is from *python*, *driver* and *monindo*, one origin; the last two rows follow from the forms. So **being bound to the session protects nobody who accepted the wrong certificate.** The login of sessions with a session key does need key material of Siemens. It is out, and stays out.

| Fact | Recorded | Reported |
|---|---|---|
| A login over TLS that succeeds | **no** | *lean* (`docs/COMPLETENESS.md`, H2): the older form on a CPU 1512SP F-1 PN V4.1.6 configured as V3.0 (level 3 to 0); the newer one with a user name on a CPU 1211C V4.7 (4 to 1) and a CPU 1512SP F-1 PN V4.1 (4 to 0). *python* #105: a CPU 1512SP-1 PN V2.9 |
| A wrong password | **no** | Older form: `0x2605990007CD0016` (*lean*). Newer form: `0x80008318FFFFFF9C`, on a CPU 1211C V4.7 and a CPU 1512SP F-1 PN V4.1 (*python*, `_handshake.py`) |
| Which form a CPU takes | **no** | The sources choose by order number and firmware in the text that names the device. They disagree on the software controller. *lean*: a CPU with V4.1.6, configured as V3.0, says V3.0 in its text and took the older form |
| What repeated failures lead to | **no** | Siemens documents a lockout for local user accounts, in which the right password is refused too, with no sign of the lockout. Nothing was found for the passwords of access levels |

Of the four conditions in [ACCESS.md](../../plus/ACCESS.md#what-would-reopen-the-login), the first three are not met. The fourth, "a server that enforces the levels, or one of another origin", is met by its letter only: the server of *monindo* refuses names and values until the password has come, but it knows one level, and shares its sources. **So slice 7 cannot begin.**

### What the two simulators can show

| | s7commplus-python 0.11.0 | monindo server 0.2.2 |
|---|---|---|
| Login | both forms, each challenge once. **Refuses nothing at any level** | both forms, and refuses everything else before. The newer one needs Java 25, and the image of s7comm-interop has Java 21 |
| Lockout | no | ends the connection after three wrong passwords, and a new one may try again |

They share their sources, and cannot show that a CPU agrees. No adapter of s7comm-interop offers a password, and a change of that is a decision of its own.

## Proposed design

1. **Slice 7 does not start before the conditions 1 to 3 of ACCESS.md are met,** or the maintainer says that reported evidence is enough. What a start without them would mean: code that is believed to be right, tested against two simulators that share their sources, and a mistake that can lock a user account of a plant. The points below are the design for then.
2. **The program names the form, and nothing chooses or changes it.** Whether the older form is one of them is open (below). If the text of the device does not fit the named form, or cannot be read, the login is refused and nothing is sent. **There is no automatic step from the newer form to the older one, and no other fallback:** not after a refusal, not after a lost reply, not on a new session, and not as a hint in an error that a program could act on.
3. **Never without a certificate that was checked.** With `InsecureAcceptAnyCertificate`, `Login` returns `ErrConfig` before anything is sent, for both forms, since whoever is at the other end gets the password or what is as good. There is no option to allow it. `RootCAs` and `PinnedSHA256` are both enough.
4. **The password comes from a function that is called once,** after everything that can be checked before has been. It returns octets that the module may overwrite, and does after the answer is built. The password is in no configuration, no field of the session, and not kept for a later login. This is best effort: Go may have copied memory, and the hash and the buffers of TLS are out of reach.
5. **It is nowhere else.** In no log, error, `String`, report, example, recording or argument of a command. The same holds for its hash, the challenge, the answer and the exported secret. A test logs in with a marked password and looks for it, in several encodings, in all that comes out.
6. **One call is one challenge and one answer.** No retry, no second form, no list. After a login that failed or has no outcome, the session refuses another `Login`: a further attempt needs a new session, which is a decision of the program. That does not count attempts over several sessions, and the documents say what a lockout is.
7. **What success is.** The CPU did not refuse, and the access level was read again. `Login` returns that level. It is what the CPU advertises, and no proof of a right. A level that did not change is returned as it is, with an error that says so. A refusal is not called "wrong password", because a lockout looks the same. No reply: `ErrOutcomeUnknown`, and the session is closed, since nobody knows what rights it has.
8. **No guessing, no recovery, no storing, no way around.** No password from a project file, and none of the key material that other implementations carry.

A sketch, without the older form:

```go
type Credentials struct {
	Form     LoginForm              // has to be named; the zero value is an error
	User     string                 // empty for the password of an access level
	Password func() ([]byte, error) // called once; the result is overwritten
}

func (s *Session) Login(ctx context.Context, c Credentials) (Access, error)
```

The test that holds what `plus` may send refuses SetVariable today. With a login it would let it through once, for the attribute of the named form, on the own session.

## Open: the older form

**Undecided, and this record has no proposal for it.** What a decision has to weigh:

- For it: the sources use it for S7-1500 V2.9 to V3.0 and S7-1200 V4.3 to V4.6. Without it those have no login here.
- Against it: who sees the exchange can guess the password offline, and can answer later challenges with the hash alone. TLS and a checked certificate keep others out. They do not help when the other end, or the place where TLS ends, is not what it should be.
- Not known: whether a CPU that takes the newer form refuses the older one.

## Alternatives

- **Choose the form by the text of the device,** as the sources do. It is convenient, and one false text from the other end would choose the weaker form.
- **Password in `Config`, and the login as a part of `Dial`.** It would be kept as long as the configuration, be printed with it, and be sent again at each new connection: that is how accounts are locked.
- **Accept a login without a checked certificate with a second option.** A program that has the certificate can pin it. One that does not would give its password to whoever answers.

## What has to come before a review

1. A recording of a login over TLS, right and wrong, by arrangement ([ACCESS.md](../../plus/ACCESS.md#what-would-reopen-the-login)).
2. What decides the form, and what repeated failures lead to.
3. A decision about the older form.
