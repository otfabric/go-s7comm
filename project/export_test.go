// SPDX-License-Identifier: MIT

package project

// ReadWithin is Read with limits that a test reaches fast.
func ReadWithin(bytes, parts int, inputs ...Input) (*Project, error) {
	return readWithin(limits{bytes: bytes, parts: parts}, inputs)
}
