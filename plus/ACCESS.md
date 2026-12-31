# Access levels and login: what is known

The evidence behind slice 4 of [ADR 0002](../docs/adr/0002-s7commplus-profile.md), collected on 2026-12-31. This module reports the access level that a CPU advertises ([README](README.md#access)). **It does not log in.** Password authentication is deferred until there is enough evidence: it is not supported, and not excluded for good.

The columns are different kinds of evidence, and none stands for another:

- *Recorded*: octets of a reply of a CPU that were published, by the word of the project that did so. All of them are from sessions **with a session key**, a kind that this module does not open. None is from a session over TLS.
- *Simulator*: the test server of s7commplus-python v0.11.0, with this module.
- *Reported*: another project says that it saw this on a CPU, without the octets.
- *Siemens*: a document of Siemens that was read for this, at its source.

Validation with a real controller: **none**, for any row.

"One origin" means S7CommPlusDriver and code that names it as a source. OpenPEData does not name it for the login, but has the same structure, and is not counted as independent. In the table, *python* is [s7commplus-python](https://github.com/gijzelaerr/s7commplus-python) at commit `f5431f5`, *lean* is [s7commplus-lean](https://github.com/gijzelaerr/s7commplus-lean) at commit `68dacdb`. A number with `#` is an issue or pull request of python.

## The access level

| Fact | Sources | Recorded | Simulator | Reported | Siemens |
|---|---|---|---|---|---|
| The level is read with GetVarSubStreamed of attribute 1842 of the session. The value is a UDInt | One origin; all agree | One request and its reply, CPU 1214C V4.2; one reply, CPU 1211C V4.5.2 (lean, `fixtures/s7-1200-v4.2-sessionkey-session.json` and `Tests.lean`; a) | The server reports the level that it is told. Its reply lacks the four zero octets that end the recorded ones, and this module accepts both | Several projects read it over TLS | Nothing: neither the request nor the attribute is documented |
| 1 is full access, 2 read access, 3 HMI access, 4 no access | One origin; all agree | The numbers 1 and 3, without saying how the CPUs were set | Nothing: the number is only passed on | node-red-contrib-s7-plus: an S7-1200 set to "No access (complete protection)", which it takes to be 4 | Four access levels with the numbers 1 to 4 and these meanings (b). That the attribute has these numbers is not said |
| 0 | python calls it "none" | no | passed on | python: CPUs without protection. lean: a CPU 1512SP F-1 PN V4.1 after a login | Not found. So it is `AccessUnknown` here |
| Codes of a refusal without a login: `0xAFF483000269FF9C`, `0x2027800000A10013` | python | no | no | One report each: a CPU 1211C V4.5.2, a SINUMERIK ONE (#266) | Nothing. So no login is concluded from a code here |
| Which requests a CPU refuses at which level | none | no | Nothing: the server refuses nothing at any level | node-red-contrib-s7-plus: browsing was refused at "No access" | By function, not by request (b) |

- (a) python has the same two replies in `tests/test_get_var_substreamed_return_value.py`. Its copy of the reply of the CPU 1214C is one octet shorter than the recorded frame in lean, whose length field fits the longer one.
- (b) [Security with SIMATIC controller](https://support.industry.siemens.com/cs/ww/en/view/77431846), V2.0, 03/2016, section 2.2. Without a password: at level 2 the hardware configuration and the blocks can be read; at level 3 there is only HMI access and the reading of diagnostic data; at level 4 there is no HMI access either. It adds that the protection takes effect when the settings are loaded and a new connection is established, and that access rights gained with a password last for the online connection, or until they are removed by hand.

## The login

Nothing of this is implemented.

| Fact | Sources | Recorded | Reported | Siemens |
|---|---|---|---|---|
| The CPU gives a challenge of 20 octets, attribute 303 | One origin | One reply, CPU 1211C V4.5.2, in a session with a session key (lean, `Tests.lean`) | – | Nothing |
| An older form, which only TLS protects: whoever can see the exchange can guess the password offline | One origin | no | lean: accepted by a CPU 1512SP F-1 PN V4.1.6 that is configured as V3.0, level 3 to 0; a wrong password refused | Nothing |
| A newer form, bound to the TLS session, with or without a user name | One origin | no | lean: accepted by a CPU 1211C V4.7 (4 to 1) and a CPU 1512SP F-1 PN V4.1 (4 to 0) | Nothing |
| Which form a CPU takes: chosen by order number and firmware in the text that names the device | They mostly agree. They differ on texts that cannot be read, and on user names with older firmware | no | python #353: on a CPU 1214C V4.7 without TLS, another number that the CPU had sent decided | Nothing |
| How a wrong password is told from a right one | They differ: by the sign of a code, by any code that is not 0, or only by reading the level again | no | Codes with a positive and with a negative number; lean did not try a wrong password in the newer form, so as not to lock the account | Nothing |
| What repeated failures lead to | No source handles it | no | – | A lockout of local user accounts can be configured (c). After several failures the CPU blocks attempts for some seconds (d). Nothing was found on the passwords of access levels |

- (c) STEP 7 V21, [Brute force attacks and countermeasures](https://docs.tia.siemens.cloud/r/en-us/v21/editing-devices-and-networks/configure-networks/secure-communication-s7-1200-s7-1500-s7-1500t-s7-1200-g2/basics-of-secure-communication-s7-1200-s7-1500-s7-1500t-s7-1200-g2/brute-force-attacks-and-countermeasures-s7-1200-s7-1500-s7-1500t-s7-1200-g2), the page itself read on 2026-12-31. From STEP 7 V21, for S7-1500 and S7-1200 G2 with firmware V4.1 or later, when it is switched on, and for local user accounts only. The defaults of its fields are 5 failed attempts, 2 minutes in which the next one counts, and 2 minutes of lockout. During the lockout the CPU refuses the right data too and gives no sign of the lockout, and a failed attempt starts it again.
- (d) IEC 62443-4-2 conformity of the S7-1500 CPUs (A5E54384186-AA, 05/2025), CR 1.11. It points to the manual of the web server, so it may be about that only.

So where the lockout is switched on, a client that logs in wrongly, or tries a second form after the first one failed, can lock a user out of a CPU that controls something, and is not told. That is why a form that is only believed to be right is not good enough here.

## What would reopen the login

1. A login over TLS recorded from a CPU, with the right password and with a wrong one, using a password and a project that are thrown away afterwards.
2. What decides which form a CPU takes: the text with its name, another number that it sends, or a setting of the project.
3. What repeated failures lead to for the passwords of access levels, over the connection of a programming device or a panel.
4. A server that enforces the levels, or one of another origin.

**Do not send a recording of a login by yourself.** It holds what is needed to guess the password. It needs an arrangement of its own with the maintainer first: open an issue that says what you could record, without attaching it ([how](README.md#reports-and-recordings-from-a-cpu)).
