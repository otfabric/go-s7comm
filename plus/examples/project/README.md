# Reading by the names of a TIA Portal project

Two programs that compare the names of a TIA Portal project with what a CPU lists over S7commPlus, and read them when they fit. Both only read, and both were tested with a simulator and recorded types, and **not yet with a physical controller**.

| Program | For |
|---|---|
| [typed](typed/main.go) | Names that are known when the program is written. They come from [generated code](../../README.md#by-the-names-of-a-tia-portal-project), and the compiler checks them and their Go types. [How to use it](#with-generated-code) |
| The one in this directory | Names that are given at run time. The rest of this page is about it |

## With generated code

[generate](generate/main.go) writes the code from the files that TIA Portal exports. It connects to nothing:

```sh
go run ./generate -package plc -out typed/plc/plc.go Types.udt Motor.db Tags.xml
```

It says what has no name, and why. `-name` takes one data block or tag, and can be repeated; `-rename Motor.bOn=Running` gives another Go name. Then change the names in [typed/main.go](typed/main.go):

```sh
go run ./typed -address 192.0.2.10 -ca project-ca.pem
```

What is compared and what is not noticed is in [the README of the module](../../README.md#by-the-names-of-a-tia-portal-project). The kept code here is for [testdata](testdata) and for one public source, and a test compares it with what the generator writes.

## With names at run time

A program to read and copy. It takes an export of TIA Portal, compares the names that you ask for with what a CPU lists over S7commPlus, and reads them when all of them fit.

```sh
go run . -address 192.0.2.10 -ca project-ca.pem \
	-source Types.udt -source Motor.db \
	Motor.Speed 'Motor.Axis[2].Speed'
```

The examples are a module of their own that is never released. To use this one, copy `bind` from [bind.go](bind.go) and change it.

## Why compare

`Program.Variable` of `plus` refuses a name that the CPU does not list. It cannot notice that a member has another type, other limits or another length than in the project, because it does not know the project. `bind` adds that.

## What it compares

Each step from the data block to the value, once, between `Browse` and `Read`:

| Project and CPU differ in | Result |
|---|---|
| The name of the data block or of a member: the CPU does not list it | `plus.ErrName`. When it lists the name with other capitals, the error says so |
| Data type, limits of an array and their order, length of a text, the number of the data block when the export has it | `errDiffers`, with both sides |
| The project does not say enough: the name is not in it, the block has know-how protection, a type or a constant is missing from the export | `errNotCompared` |
| It is not known how a CPU describes it, so nothing shows a difference: a member of a type of the system such as `IEC_TIMER` or `TON_TIME`; a named value type; a hardware type such as `HW_PWM` that comes as its base `UInt`; another length of the texts in an array of more than one dimension; other limits in an array of more than three; a data block for which the CPU sent no number | `errNotCompared` |
| Order of the members; members that only the CPU has | No error: a read uses the numbers that this CPU gave, and not positions |

One name that does not fit refuses the whole list, and the error has all of them. STEP 7 takes `Speed` and `speed` for the same name. `plus` does not, and this example does not guess: write names as the project has them.

## What a match means

**The names that you asked for fit. That does not show that the CPU runs this project.** These differences give no error, and each has a test with that name:

- **A user type that was exchanged for another with the same members.** The CPU sends no names of types (`TestBindLimitationAnotherUserType`).
- **Start values, comments, the kind of access, and names that were not asked for** (`TestBindLimitationNotCompared`).
- **A change after `Browse`.** `bind` has only what `Browse` found (`TestBindLimitationOnlyWhatBrowseFound`). `Session.Read` looks again after the values and gives `plus.ErrStale` when a variable has changed: then browse and bind again. It misses a change that is undone before that check is over (`TestReadLimitationChangedBackDuringTheComparison` in [plus](../../read_session_test.go)).

Together this is a best-effort consistency check, and no atomic guarantee.

## Which data blocks

| In | Out, with an error |
|---|---|
| Global data blocks with optimized or standard access, also of a user type | Know-how protection: the export can lack members |
| Structures and user types, also in arrays | Data blocks of a function block, of a type of the system or of an array; members of a type of the system, such as timers and counters |
| Single values and elements; whole arrays of them | A structure as a whole, whose members are not compared then; members that are a `DTL` or a named value type |

The program writes texts of the CPU in quotation marks, with line breaks and control characters written out. When a variable has no value, it writes the values that came and ends with an error for each that did not.

The values have the [Go types of `plus`](../../README.md#reading). `plus.Value[T]` gives one, and a wrong `T` is an error at run time and not one of the compiler. A whole array is a slice. There are no Go structures: generated code has them.

## What it rests on

These are different things, and none stands for another:

| Part | Recorded, by the word of others | Simulator (test server of s7commplus-python) | Own tests |
|---|---|---|---|
| Names, types, limits and lengths against an export | one optimized data block of one CPU 1512C-1 PN with a public source, `GT_Array_Opt`: 58 of its 88 names fit; the recording lacks 18 and has 12 without their type. TLS not known | that recording, replayed | yes |
| Structures | the types, without a public source for them | replayed, against an export that we wrote | yes |
| User types, a data block of a user type | none | none | yes |
| Values read by a bound name | none | yes | yes |

Validation with a real controller: **none**.

## Tests

```sh
make plus-example     # linters, vulnerabilities and tests; part of make plus
make plus-interop     # also runs both programs against the test server, with Docker
make generate         # writes the kept code again
```
