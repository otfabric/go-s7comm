# A small plant

Written by hand for the tests of package `gen`, in the forms that TIA Portal exports. TIA Portal did not make these files, and they describe no real plant. They have one case of each kind:

| Name | Has |
|---|---|
| `Motor` | Standard access; `manifest.json` gives every offset, so the layout is `verified`. The offsets were worked out by hand from the rules in [ADR 0001](../../../docs/adr/0001-project-model.md) |
| `Curve` | A data block that is an array |
| `Spare` | Standard access, and nothing gives its number |
| `Recipe` | Optimized access: it has no offsets |
| `Legacy` | A type that the sources do not have |
| `tags.xml` | A tag in each area, one past the process image and one without an address |
