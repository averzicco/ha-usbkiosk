package touch

import "encoding/binary"

// FieldSpec describes a bitfield inside a HID input report.
type FieldSpec struct {
	BitOffset  int `json:"bit_offset"`
	BitSize    int `json:"bit_size"`
	LogicalMin int `json:"logical_min"`
	LogicalMax int `json:"logical_max"`
}

// ReportLayout describes the first contact's tip/X/Y fields in a HID touch report.
type ReportLayout struct {
	ReportID int       `json:"report_id"`
	Tip      FieldSpec `json:"tip"`
	X        FieldSpec `json:"x"`
	Y        FieldSpec `json:"y"`
}

func signedLE(raw []byte) int {
	if len(raw) == 0 {
		return 0
	}
	var v uint32
	for i, b := range raw {
		v |= uint32(b) << (8 * i)
	}
	shift := 32 - 8*len(raw)
	return int(int32(v<<shift) >> shift)
}

func unsignedLE(raw []byte) int {
	var v int
	for i, b := range raw {
		v |= int(b) << (8 * i)
	}
	return v
}

type usagePair struct {
	page  int
	usage int
}

type globalState struct {
	usagePage   int
	logicalMin  int
	logicalMax  int
	reportSize  int
	reportCount int
	reportID    int
}

// ParseHIDTouchDescriptor parses a USB HID Report Descriptor and extracts the first contact's layout.
func ParseHIDTouchDescriptor(desc []byte) *ReportLayout {
	var g globalState
	var stack []globalState
	var usages []usagePair
	var usageMin, usageMax *usagePair

	bitOffsets := map[int]int{}
	type partial struct {
		tip, x, y *FieldSpec
	}
	fieldsByReport := map[int]*partial{}
	var reportOrder []int

	for i := 0; i < len(desc); {
		b := desc[i]
		i++
		if b == 0xFE { // Long item
			if i+1 >= len(desc) {
				break
			}
			i += 2 + int(desc[i])
			continue
		}
		size := int(b & 0x03)
		if size == 3 {
			size = 4
		}
		itemType := (b >> 2) & 0x03
		tag := (b >> 4) & 0x0F
		if i+size > len(desc) {
			break
		}
		raw := desc[i : i+size]
		i += size

		switch itemType {
		case 1: // Global
			switch tag {
			case 0:
				g.usagePage = unsignedLE(raw)
			case 1:
				g.logicalMin = signedLE(raw)
			case 2:
				if g.logicalMin >= 0 {
					g.logicalMax = unsignedLE(raw)
				} else {
					g.logicalMax = signedLE(raw)
				}
			case 7:
				g.reportSize = unsignedLE(raw)
			case 8:
				g.reportID = unsignedLE(raw)
			case 9:
				g.reportCount = unsignedLE(raw)
			case 10:
				stack = append(stack, g)
			case 11:
				if len(stack) > 0 {
					g = stack[len(stack)-1]
					stack = stack[:len(stack)-1]
				}
			}
		case 2: // Local
			switch tag {
			case 0:
				if size == 4 {
					u := unsignedLE(raw)
					usages = append(usages, usagePair{(u >> 16) & 0xFFFF, u & 0xFFFF})
				} else {
					usages = append(usages, usagePair{g.usagePage, unsignedLE(raw)})
				}
			case 1:
				u := unsignedLE(raw)
				if size == 4 {
					p := usagePair{(u >> 16) & 0xFFFF, u & 0xFFFF}
					usageMin = &p
				} else {
					p := usagePair{g.usagePage, u}
					usageMin = &p
				}
			case 2:
				u := unsignedLE(raw)
				if size == 4 {
					p := usagePair{(u >> 16) & 0xFFFF, u & 0xFFFF}
					usageMax = &p
				} else {
					p := usagePair{g.usagePage, u}
					usageMax = &p
				}
			}
		case 0: // Main
			if tag == 8 { // Input
				flags := unsignedLE(raw)
				isConst := (flags & 0x01) != 0
				curBit := bitOffsets[g.reportID]

				var expanded []usagePair
				if len(usages) > 0 {
					expanded = append(expanded, usages...)
				} else if usageMin != nil && usageMax != nil && usageMin.page == usageMax.page {
					for u := usageMin.usage; u <= usageMax.usage; u++ {
						expanded = append(expanded, usagePair{usageMin.page, u})
					}
				}

				if !isConst && g.reportSize > 0 && g.reportCount > 0 {
					pf, ok := fieldsByReport[g.reportID]
					if !ok {
						pf = &partial{}
						fieldsByReport[g.reportID] = pf
						reportOrder = append(reportOrder, g.reportID)
					}
					for idx := 0; idx < g.reportCount; idx++ {
						var up usagePair
						if len(expanded) > 0 {
							if idx < len(expanded) {
								up = expanded[idx]
							} else {
								up = expanded[len(expanded)-1]
							}
						}
						fs := FieldSpec{
							BitOffset:  curBit + idx*g.reportSize,
							BitSize:    g.reportSize,
							LogicalMin: g.logicalMin,
							LogicalMax: g.logicalMax,
						}
						switch {
						case up.page == 0x0D && up.usage == 0x42 && pf.tip == nil:
							pf.tip = &fs
						case up.page == 0x01 && up.usage == 0x30 && pf.x == nil:
							pf.x = &fs
						case up.page == 0x01 && up.usage == 0x31 && pf.y == nil:
							pf.y = &fs
						}
					}
				}
				bitOffsets[g.reportID] = curBit + g.reportSize*g.reportCount
			}
			usages = usages[:0]
			usageMin = nil
			usageMax = nil
		}
	}

	for _, rid := range reportOrder {
		pf := fieldsByReport[rid]
		if pf.tip != nil && pf.x != nil && pf.y != nil {
			return &ReportLayout{
				ReportID: rid,
				Tip:      *pf.tip,
				X:        *pf.x,
				Y:        *pf.y,
			}
		}
	}
	return nil
}

// ExtractBits extracts an unsigned little-endian bitfield from payload.
func ExtractBits(payload []byte, bitOffset, bitSize int) int {
	byteOff := bitOffset / 8
	bitShift := bitOffset % 8
	needBytes := (bitShift + bitSize + 7) / 8
	if byteOff+needBytes > len(payload) || needBytes > 8 {
		return 0
	}
	var val uint64
	for i := 0; i < needBytes; i++ {
		val |= uint64(payload[byteOff+i]) << (8 * i)
	}
	mask := (uint64(1) << bitSize) - 1
	return int((val >> bitShift) & mask)
}

// DecodeTouchPacket decodes a raw USB HID interrupt packet into (tipDown, rawX, rawY, ok).
func DecodeTouchPacket(layout *ReportLayout, data []byte) (bool, int, int, bool) {
	if layout == nil || len(data) == 0 {
		return false, 0, 0, false
	}
	payload := data
	if layout.ReportID != 0 {
		if int(data[0]) != layout.ReportID {
			return false, 0, 0, false
		}
		payload = data[1:]
	}
	tip := ExtractBits(payload, layout.Tip.BitOffset, layout.Tip.BitSize) != 0
	rawX := ExtractBits(payload, layout.X.BitOffset, layout.X.BitSize)
	rawY := ExtractBits(payload, layout.Y.BitOffset, layout.Y.BitSize)
	return tip, rawX, rawY, true
}

// ParseHIDConfigDescriptor extracts (wDescriptorLength, interruptInEP, maxPacketSize)
// from a raw USB Configuration Descriptor.
func ParseHIDConfigDescriptor(cfg []byte) (reportLen int, epIn byte, maxPkt int) {
	for i := 0; i+2 <= len(cfg); {
		bLen := int(cfg[i])
		bType := cfg[i+1]
		if bLen < 2 || i+bLen > len(cfg) {
			break
		}
		if bType == 0x21 && bLen >= 9 && reportLen == 0 {
			numDesc := int(cfg[i+5])
			off := i + 6
			for k := 0; k < numDesc && off+3 <= i+bLen; k++ {
				if cfg[off] == 0x22 {
					reportLen = int(binary.LittleEndian.Uint16(cfg[off+1 : off+3]))
					break
				}
				off += 3
			}
		} else if bType == 0x05 && bLen >= 7 && epIn == 0 {
			addr := cfg[i+2]
			attr := cfg[i+3]
			if (addr&0x80) != 0 && (attr&0x03) == 0x03 {
				epIn = addr
				maxPkt = int(binary.LittleEndian.Uint16(cfg[i+4:i+6])) & 0x07FF
			}
		}
		i += bLen
	}
	return reportLen, epIn, maxPkt
}
