# A pump of an S7-300 with values to write

Written by hand for the tests of packages `gen` and `twin`, in the form that TIA Portal exports. TIA Portal did not make these files, and they describe no real plant.

`Pump` is an export in XML with a verified layout, as [Drive](../writes/README.md) is, but it has only types that an S7-300 has. That is the one family for which it is recorded that a CPU tells the length of a data block, which a write with generated code needs. Each value but `Reset` has a start value, and the marker is that of the layout.

After a change of the data block the tests say which values the marker needs. Enter them in `Pump.xml`, and in the bytes in `twin/twin_test.go`.
