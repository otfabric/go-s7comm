# Values of s7-ground-truth

`values.json` has the 216 different values in `expected_values.json` of [gijzelaerr/s7-ground-truth](https://github.com/gijzelaerr/s7-ground-truth) at commit `faab0c3919df4ec4e2a8803b3adb759e1661d604`. Licence: MIT, in [LICENSE](LICENSE).

| | |
|---|---|
| SHA-256 of the original | `f3c7708c4e41687be455084bbaf836e3943abefc2c9102e209f144629317ab36` |
| SHA-256 of this file | `48884836d42fdede834105d2277eae08910027ecc14d5c6eb5165521d1d297e0` |
| Changed | One entry for each combination of data type, octets and value, with the path of the first one, and only these four fields |
| Left out | `StrEscapes`, where the project says that CPUs read something else than it expected |

`raw_hex` is the value in the memory of the CPU. The project says that it read all of them by name with s7commplus-python from CPUs, S7-1200 with V4.0 and V4.1 or later and S7-1500 with V1.8 and another version, and that they matched. It has no traffic of that.

`TestReadGroundTruth` puts the octets into the kind of value in which a CPU sends the data type, according to the sources, and compares what `Session.Read` makes of it. Of a `DTL` it makes the values of the eight members, by which that project says it read them. So the values and their octets are the evidence here, and not how they travel.
