// SPDX-License-Identifier: MIT

package twin

import "github.com/otfabric/go-s7comm/project"

// fact says whether something was recorded of a family, and what. What was not is not known,
// and then the twin does what refuses more.
type fact struct {
	recorded bool
	evidence string // of testdata/captures, or what is missing
}

// behaviour is what families can differ in.
type behaviour struct {
	// lengths: the CPU tells the length of a data block, with the block information. The same
	// recordings have it list its data blocks and say how many there are, so a twin does all
	// three or none.
	lengths fact
	// readOnly: it refuses a write to a write-protected data block with the code 0x03.
	// That is the only code that is recorded, so each twin gives it.
	readOnly fact
}

// families has no entry that follows from another one (ADR 0005, point 5). A family that
// is not in it, and none, are not known.
var families = map[project.Family]behaviour{
	project.FamilyS7300: {
		lengths: fact{true, "seven data blocks, in gymgit/step7-v5.5_s7-300_download-blocks.pcapng, gymgit/tia-v13_s7-300_download-ob1.pcapng, " +
			"gymgit/tia-v13_s7-300_go-online.pcapng and wireshark/unknown_s7-300_list-blocks.pcap"},
		readOnly: fact{false, "0x03 is recorded for a timer and a counter, in gymgit/snap7_s7-300_client-demo.pcapng, and for no data block"},
	},
	project.FamilyS7400: {
		lengths:  fact{false, "no recording of an S7-400 has a request about its blocks"},
		readOnly: fact{false, "no recording of an S7-400 has a refused write"},
	},
	project.FamilyS71200: {
		lengths:  fact{false, "no recording of an S7-1200 has a request about its blocks"},
		readOnly: fact{true, "one data block, in python-snap7/python-snap7_s7-1200_write-protected-db.pcapng"},
	},
	project.FamilyS71500: {
		lengths:  fact{false, "there is no recording of an S7-1500"},
		readOnly: fact{false, "there is no recording of an S7-1500"},
	},
}
