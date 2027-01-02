# A small plant

Written by hand for the tests of packages `gen` and `typed`, in the forms that TIA Portal exports. TIA Portal did not make these files, and they describe no real plant. They have one case of each kind:

| Name | Has |
|---|---|
| `Motor` | Optimized access and no number. Every kind of array, a PLC data type, a structure, a `DTL`, and what cannot be read as a whole: a type of the controller, and an array with more elements than one value has |
| `Data block.1` | A data block of a PLC data type, with a point in its name |
| `All types` | A member of each data type with another Go type, or another form on the wire |
| `Pump` | A data block in XML, with its number |
| `Curve` | A data block that is an array |
| `Legacy` | A type and a limit that the sources do not have |
| `tags.xml` | A tag in each area, one past the process image and one without an address |
