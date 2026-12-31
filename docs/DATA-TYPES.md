# Data types

The types of the [TIA Portal Information System, STEP 7 V20, section "Data types"](https://docs.tia.siemens.cloud/r/en-us/v20/data-types), and what packages `project`, `gen` and `typed` do with a member of a data block that has one. A test compares each row with the code (`TestTypes`), so neither can change alone. Of the types under [Not supported](#not-supported) it checks only that a data block with one gets no offsets: their lengths and CPUs are copied from Siemens' pages.

"Here" says:

- **read:** the type has a known place, and generated code reads it. Which of them can also be written is in [ADR 0004](adr/0004-writes-from-generated-code.md).
- **place only:** its length is documented and not what is where inside it. Members after it have their right place. It is no value of its own in generated code, which lists it as left out, and which writes no value of a data block that has one.
- anything else is the reason why it is not supported. A data block that has it anyway gets no offsets.

The lengths are those with standard access. A data block with optimized access has no fixed places, whatever its types are, and classic S7comm does not reach it. A package that reads and writes by address, such as `client`, does not need to know a type.

## Elementary types

| Type | CPUs | Bytes | Values of | Here |
|---|---|---|---|---|
| `Bool` | 300/400 1200 1500 | 1 bit | its own | read |
| `Byte` | 300/400 1200 1500 | 1 | its own | read |
| `Word` | 300/400 1200 1500 | 2 | its own | read |
| `DWord` | 300/400 1200 1500 | 4 | its own | read |
| `LWord` | 1500 | 8 | its own | read |
| `SInt` | 1200 1500 | 1 | its own | read |
| `Int` | 300/400 1200 1500 | 2 | its own | read |
| `DInt` | 300/400 1200 1500 | 4 | its own | read |
| `USInt` | 1200 1500 | 1 | its own | read |
| `UInt` | 1200 1500 | 2 | its own | read |
| `UDInt` | 1200 1500 | 4 | its own | read |
| `LInt` | 1500 | 8 | its own | read |
| `ULInt` | 1500 | 8 | its own | read |
| `Real` | 300/400 1200 1500 | 4 | its own | read |
| `LReal` | 1200 1500 | 8 | its own | read |
| `S5Time` | 300/400 1500 | 2 | its own | read |
| `Time` | 300/400 1200 1500 | 4 | its own | read |
| `LTime` | 1500 | 8 | its own | read |
| `Date` | 300/400 1200 1500 | 2 | its own | read |
| `Time_Of_Day` or `TOD` | 300/400 1200 1500 | 4 | its own | read |
| `LTime_Of_Day` or `LTOD` | 1500 | 8 | its own | read |
| `Date_And_Time` or `DT` | 300/400 1500 | 8 | its own | read |
| `LDT` or `Date_And_LTime` | 1500 | 8 | its own | read |
| `DTL` | 1200 1500 | 12 | its own | read |
| `Char` | 300/400 1200 1500 | 1 | its own | read |
| `WChar` | 1200 1500 | 2 | its own | read |
| `String` | 300/400 1200 1500 | length + 2 | its own | read |
| `WString` | 1200 1500 | 2 × length + 4 | its own | read |

## Hardware and connection types

These have the values of another type.

| Type | CPUs | Bytes | Values of | Here |
|---|---|---|---|---|
| `HW_ANY` | 1200 1500 | 2 | `UInt` | read |
| `HW_DEVICE` | 1200 1500 | 2 | `UInt` | read |
| `HW_DPMASTER` | 1500 | 2 | `UInt` | read |
| `HW_DPSLAVE` | 1200 1500 | 2 | `UInt` | read |
| `HW_IO` | 1200 1500 | 2 | `UInt` | read |
| `HW_IOSYSTEM` | 1200 1500 | 2 | `UInt` | read |
| `HW_SUBMODULE` | 1200 1500 | 2 | `UInt` | read |
| `HW_MODULE` | 1500 | 2 | `UInt` | read |
| `HW_INTERFACE` | 1200 1500 | 2 | `UInt` | read |
| `HW_IEPORT` | 1200 1500 | 2 | `UInt` | read |
| `HW_HSC` | 1200 1500 | 2 | `UInt` | read |
| `HW_PWM` | 1200 1500 | 2 | `UInt` | read |
| `HW_PTO` | 1200 1500 | 2 | `UInt` | read |
| `PORT` | 1200 1500 | 2 | `UInt` | read |
| `RTM` | 1200 1500 | 2 | `UInt` | read |
| `PIP` | 1500 | 2 | `UInt` | read |
| `OB_ANY` | 1200 1500 | 2 | `Int` | read |
| `OB_DELAY` | 1200 1500 | 2 | `Int` | read |
| `OB_TOD` | 1200 1500 | 2 | `Int` | read |
| `OB_CYCLIC` | 1200 1500 | 2 | `Int` | read |
| `OB_ATT` | 1200 1500 | 2 | `Int` | read |
| `OB_PCYCLE` | 1200 1500 | 2 | `Int` | read |
| `OB_HWINT` | 1200 1500 | 2 | `Int` | read |
| `OB_DIAG` | 1200 1500 | 2 | `Int` | read |
| `OB_TIMEERROR` | 1200 1500 | 2 | `Int` | read |
| `OB_STARTUP` | 1200 1500 | 2 | `Int` | read |
| `CONN_ANY` | 1200 1500 | 2 | `Word` | read |
| `CONN_PRG` | 1200 1500 | 2 | `Word` | read |
| `CONN_OUC` | 1200 1500 | 2 | `Word` | read |
| `CONN_R_ID` | 1500 | 4 | `DWord` | read |
| `DB_ANY` | 1200 1500 | 2 | `UInt` | read |
| `DB_WWW` | 1200 1500 | 2 | `UInt` | read |
| `DB_DYN` | 1200 1500 | 2 | `UInt` | read |
| `C_ALARM_S` | 300/400 | 4 | `DWord` | read |
| `C_ALARM_SD` | 300/400 | 4 | `DWord` | read |
| `EVENT_ANY` | 1200 1500 | 4 | `DWord` | read |
| `EVENT_ATT` | 1200 1500 | 4 | `DWord` | read |
| `EVENT_HWINT` | 1200 1500 | 4 | `DWord` | read |
| `OPC_UA_LocalizedTextEncodingMask` | 1200 1500 | 1 | `Byte` | read |
| `OPC_UA_ByteStringActualLength` | 1200 1500 | 4 | `UDInt` | read |

Not from Siemens' pages, but from the data blocks of s7-ground-truth, which were read back from controllers: the length of `EVENT_ANY`, `OPC_UA_LocalizedTextEncodingMask` and `OPC_UA_ByteStringActualLength`. `EVENT_ATT` and `EVENT_HWINT` have the same base as `EVENT_ANY`, and were not measured.

## System data types

The page "System data types" gives their lengths. Neither it nor any source found so far says at which byte `PT`, `ET`, `IN` or `Q` of an `IEC_TIMER` lies, and none is guessed. That such a type starts and ends at an even byte is the rule for structures. No measured data block with standard access confirms it for these types: a manifest with the offsets that TIA Portal shows does.

| Type | CPUs | Bytes | Values of | Here |
|---|---|---|---|---|
| `IEC_TIMER` | 1200 1500 | 16 | its length only | place only |
| `IEC_LTIMER` | 1500 | 32 | its length only | place only |
| `IEC_SCOUNTER` | 1200 1500 | 3 | its length only | place only |
| `IEC_USCOUNTER` | 1200 1500 | 3 | its length only | place only |
| `IEC_COUNTER` | 1200 1500 | 6 | its length only | place only |
| `IEC_UCOUNTER` | 1200 1500 | 6 | its length only | place only |
| `IEC_DCOUNTER` | 1200 1500 | 12 | its length only | place only |
| `IEC_UDCOUNTER` | 1200 1500 | 12 | its length only | place only |
| `IEC_LCOUNTER` | 1500 | 24 | its length only | place only |
| `IEC_ULCOUNTER` | 1500 | 24 | its length only | place only |
| `ERROR_STRUCT` or `ErrorStruct` | 1200 1500 | 28 | its length only | place only |
| `NREF` | 1200 1500 | 8 | its length only | place only |
| `CREF` | 1200 1500 | 8 | its length only | place only |
| `VREF` | 1200 1500 | 12 | its length only | place only |
| `SSL_HEADER` | 300/400 | 4 | its length only | place only |
| `CONDITIONS` | 1200 | 52 | its length only | place only |
| `TADDR_Param` | 1200 1500 | 8 | its length only | place only |
| `TCON_Param` | 1200 1500 | 64 | its length only | place only |
| `HSC_Period` | 1200 | 12 | its length only | place only |
| `AssocValues` | 1200 1500 | 16 | its length only | place only |
| `ResolvedSymbol` | 1500 | 3 | its length only | place only |

A type with another name, such as `TON_TIME`, `CTU_INT` or that of a technology object, is not on that page. A data block with one gets no offsets.

## Types of the project

| Type | Here |
|---|---|
| `Array` | One to six dimensions, with limits that are numbers, constants of the project or named values |
| `Struct` and PLC data types (UDT) | Each member by itself, nested up to 32 levels |
| Instance of a function block | Not supported: its members are in the function block, which is not read |
| Named value types (S7-1500, `.nvt`) | Read, with the values of the type that they are made of. The names of the values are in `Project.NamedTypes`. Written after the documented syntax: no file of TIA Portal was at hand. Types in a `NAMESPACE` are left out and reported, because Siemens' page does not show how a data block names one |

## Not supported

| Type | CPUs | Bytes | Values of | Here |
|---|---|---|---|---|
| `POINTER` | 300/400 1500 | 6 | - | A parameter or temporary variable of a block, not a member of a data block |
| `ANY` | 300/400 1500 | 10 | - | A parameter or temporary variable of a block, not a member of a data block |
| `REMOTE` | 300/400 1500 | 10 | - | An `ANY` for the parameters of `PUT` and `GET` |
| `VARIANT` | 1200 1500 | none | - | It takes no room in a data block: Siemens does not let one be declared there |
| `REF_TO` | 1500 | not given | - | A reference is a temporary variable, and leads to memory with optimized access only, which classic S7comm does not reach. A source file with one in a data block is refused |
| `TIMER`, `COUNTER` | 300/400 1500 | 2 | - | As a member it is a block parameter. A tag of the areas T and C with this type is read |
| `BLOCK_FC`, `BLOCK_FB` | 300/400 1500 | 2 | - | A block parameter, not a member of a data block |
| `BLOCK_DB`, `BLOCK_SDB` | 300/400 | 2 | - | A block parameter, not a member of a data block |
| `VOID` | 300/400 1200 1500 | none | - | It says that a function has no result |
| `PARAMETER` | 1200 1500 | none | - | It passes a parameter on to a block that is called |
| `C_ALARM`, `C_ALARM_8`, `C_ALARM_8P`, `C_AR_SEND`, `C_NOTIFY`, `C_NOTIFY_8P` | 300/400 | not given | - | A parameter of the alarm blocks. Siemens gives no length for it |
| `AOM_IDENT` | 1200 1500 | not given | - | Siemens names it as what `EVENT_ANY` is made of, and does not say more |
