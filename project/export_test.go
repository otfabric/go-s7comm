// SPDX-License-Identifier: MIT

package project

// ReadWithin is Read with limits that a test reaches fast.
func ReadWithin(bytes, parts int, inputs ...Input) (*Project, error) {
	return readWithin(limits{bytes: bytes, parts: parts}, inputs)
}

// KnownTypes returns the names of the types that need no declaration.
func KnownTypes() (names []string) {
	for _, k := range knownTypes {
		names = append(names, k.name)
		if k.also != "" {
			names = append(names, k.also)
		}
	}
	return names
}
