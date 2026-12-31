// SPDX-License-Identifier: MIT

package plus

import "fmt"

// DataType is the type of a member, or of the elements of an array, as the
// number that the CPU sends. String has its name in TIA Portal.
type DataType uint8

const typeStruct DataType = 17

// dataTypes has the numbers that a source names and that TIA Portal has a type
// for. Two of them are Bool: 1 is one bit, and 40 is a whole octet, as an
// optimized block has it.
var dataTypes = map[DataType]string{
	1: "Bool", 2: "Byte", 3: "Char", 4: "Word", 5: "Int", 6: "DWord", 7: "DInt", 8: "Real",
	9: "Date", 10: "Time_Of_Day", 11: "Time", 12: "S5Time", 14: "Date_And_Time",
	typeStruct: "Struct", 19: "String", 20: "Pointer", 21: "function block", 22: "Any",
	23: "Block_FB", 24: "Block_FC", 25: "Block_DB", 26: "Block_SDB", 28: "Counter", 29: "Timer",
	30: "IEC_COUNTER", 31: "IEC_TIMER", 40: "Bool",
	48: "LReal", 49: "ULInt", 50: "LInt", 51: "LWord", 52: "USInt", 53: "UInt", 54: "UDInt", 55: "SInt",
	61: "WChar", 62: "WString", 63: "Variant", 64: "LTime", 65: "LTime_Of_Day", 66: "Date_And_LTime", 67: "DTL",
	68: "IEC_LTIMER", 69: "IEC_SCOUNTER", 70: "IEC_DCOUNTER", 71: "IEC_LCOUNTER",
	72: "IEC_UCOUNTER", 73: "IEC_USCOUNTER", 74: "IEC_UDCOUNTER", 75: "IEC_ULCOUNTER",
	96: "Remote", 128: "AOM_IDENT", 129: "EVENT_ANY", 130: "EVENT_ATT", 134: "EVENT_HWINT",
	144: "HW_ANY", 145: "HW_IOSYSTEM", 146: "HW_DPMASTER", 147: "HW_DEVICE", 148: "HW_DPSLAVE",
	149: "HW_IO", 150: "HW_MODULE", 151: "HW_SUBMODULE", 152: "HW_HSC", 153: "HW_PWM", 154: "HW_PTO",
	155: "HW_INTERFACE", 156: "HW_IEPORT",
	160: "OB_ANY", 161: "OB_DELAY", 162: "OB_TOD", 163: "OB_CYCLIC", 164: "OB_ATT",
	168: "CONN_ANY", 169: "CONN_PRG", 170: "CONN_OUC", 171: "CONN_R_ID",
	173: "PORT", 174: "RTM", 175: "PIP",
	192: "OB_PCYCLE", 193: "OB_HWINT", 195: "OB_DIAG", 196: "OB_TIMEERROR", 197: "OB_STARTUP",
	200: "OPC_UA_LocalizedTextEncodingMask", 201: "OPC_UA_ByteStringActualLength",
	208: "DB_ANY", 209: "DB_WWW", 210: "DB_DYN",
}

func (t DataType) known() bool { return dataTypes[t] != "" }

func (t DataType) String() string {
	if name := dataTypes[t]; name != "" {
		return name
	}
	return fmt.Sprintf("type %d", uint8(t))
}
