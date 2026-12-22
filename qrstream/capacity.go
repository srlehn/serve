package qrstream

import (
	"fmt"

	"github.com/skip2/go-qrcode"
)

// Level is the QR error correction level.
type Level int

const (
	Q Level = iota // ~25% recovery; zero value and default
	L              // ~7%
	M              // ~15%
	H              // ~30%
)

// ParseLevel interprets the level names shared by the QR senders.
func ParseLevel(name string) (Level, error) {
	switch name {
	case "L":
		return L, nil
	case "M":
		return M, nil
	case "Q":
		return Q, nil
	case "H":
		return H, nil
	default:
		return Q, fmt.Errorf("QR error correction must be L, M, Q or H")
	}
}

func (l Level) String() string {
	switch l {
	case L:
		return `L`
	case M:
		return `M`
	case Q:
		return `Q`
	case H:
		return `H`
	default:
		return fmt.Sprintf("Level(%d)", l)
	}
}

func (l Level) recovery() qrcode.RecoveryLevel {
	// skip2 names Q-level "High" and H-level "Highest".
	switch l {
	case L:
		return qrcode.Low
	case M:
		return qrcode.Medium
	case Q:
		return qrcode.High
	case H:
		return qrcode.Highest
	default:
		return qrcode.High
	}
}

// byteCapacity is the maximum number of data bytes in 8-bit byte mode
// per symbol version and EC level (ISO/IEC 18004). Columns are L, M, Q, H.
var byteCapacity = [41][4]int{
	1:  {17, 14, 11, 7},
	2:  {32, 26, 20, 14},
	3:  {53, 42, 32, 24},
	4:  {78, 62, 46, 34},
	5:  {106, 84, 60, 44},
	6:  {134, 106, 74, 58},
	7:  {154, 122, 86, 64},
	8:  {192, 152, 108, 84},
	9:  {230, 180, 130, 98},
	10: {271, 213, 151, 119},
	11: {321, 251, 177, 137},
	12: {367, 287, 203, 155},
	13: {425, 331, 241, 177},
	14: {458, 362, 258, 194},
	15: {520, 412, 292, 220},
	16: {586, 450, 322, 250},
	17: {644, 504, 364, 280},
	18: {718, 560, 394, 310},
	19: {792, 624, 442, 338},
	20: {858, 666, 482, 382},
	21: {929, 711, 509, 403},
	22: {1003, 779, 565, 439},
	23: {1091, 857, 611, 461},
	24: {1171, 911, 661, 511},
	25: {1273, 997, 715, 535},
	26: {1367, 1059, 751, 593},
	27: {1465, 1125, 805, 625},
	28: {1528, 1190, 868, 658},
	29: {1628, 1264, 908, 698},
	30: {1732, 1370, 982, 742},
	31: {1840, 1452, 1030, 790},
	32: {1952, 1538, 1112, 842},
	33: {2068, 1628, 1168, 898},
	34: {2188, 1722, 1228, 958},
	35: {2303, 1809, 1283, 983},
	36: {2431, 1911, 1351, 1051},
	37: {2563, 1989, 1423, 1093},
	38: {2699, 2099, 1499, 1139},
	39: {2809, 2213, 1579, 1219},
	40: {2953, 2331, 1663, 1273},
}

// Capacity returns the data bytes a symbol of the given version and EC
// level can carry in byte mode.
func Capacity(version int, level Level) int {
	if version < 1 || version > 40 {
		return 0
	}
	var column int
	switch level {
	case L:
		column = 0
	case M:
		column = 1
	case Q:
		column = 2
	case H:
		column = 3
	default:
		return 0
	}
	return byteCapacity[version][column]
}
