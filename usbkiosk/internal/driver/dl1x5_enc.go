package driver

import "bytes"

func readBE16(b []byte, off int, swapBytes bool) uint16 {
	if swapBytes {
		return uint16(b[off+1])<<8 | uint16(b[off])
	}
	return uint16(b[off])<<8 | uint16(b[off+1])
}

// DiffEncode compares curr against prev (width*height*2 bytes, 16-bit RGB565),
// emitting DisplayLink DL-1x5 commands into out:
//   - 0xAF 0x69 (RL16) when a changed span compresses smaller with RLE
//   - 0xAF 0x68 (RAW16) otherwise
//
// prev is updated in place for all emitted pixels. Output ends with 0xAF 0xA0.
// Returns the number of bytes written to out (0 if no pixels changed).
func DiffEncode(prev, curr []byte, width, height int, swapBytes bool, out []byte) int {
	if len(out) < 16 {
		return 0
	}
	stride := width * 2
	if len(prev) < stride*height || len(curr) < stride*height {
		return 0
	}
	limit := len(out) - 2
	pos := 0

	for y := 0; y < height; y++ {
		rowOff := y * stride
		cRow := curr[rowOff : rowOff+stride]
		pRow := prev[rowOff : rowOff+stride]

		if bytes.Equal(pRow, cRow) {
			continue
		}

		x := 0
		for x < width {
			for x < width && pRow[x*2] == cRow[x*2] && pRow[x*2+1] == cRow[x*2+1] {
				x++
			}
			if x >= width {
				break
			}

			start := x
			end := x
			for x < width && (x-start) < 255 {
				if pRow[x*2] != cRow[x*2] || pRow[x*2+1] != cRow[x*2+1] {
					x++
					end = x
				} else {
					gap := 0
					for x+gap < width && gap < 5 &&
						pRow[(x+gap)*2] == cRow[(x+gap)*2] &&
						pRow[(x+gap)*2+1] == cRow[(x+gap)*2+1] {
						gap++
					}
					if gap >= 5 || x+gap >= width || (x+gap-start) >= 255 {
						break
					}
					x += gap
				}
			}

			count := end - start
			if count <= 0 {
				continue
			}
			if count > 255 {
				count = 255
				end = start + 255
			}

			rleRuns := 0
			for i := start; i < end; {
				px := readBE16(cRow, i*2, swapBytes)
				j := i + 1
				for j < end && (j-i) < 255 && readBE16(cRow, j*2, swapBytes) == px {
					j++
				}
				rleRuns++
				i = j
			}

			rawPayload := count * 2
			rlePayload := rleRuns * 3
			useRLE := rlePayload < rawPayload
			needed := 6 + rawPayload
			if useRLE {
				needed = 6 + rlePayload
			}

			if pos+needed > limit {
				out[pos] = 0xAF
				out[pos+1] = 0xA0
				return pos + 2
			}

			addr := uint32(rowOff + start*2)
			out[pos] = 0xAF
			if useRLE {
				out[pos+1] = 0x69
			} else {
				out[pos+1] = 0x68
			}
			out[pos+2] = byte((addr >> 16) & 0xFF)
			out[pos+3] = byte((addr >> 8) & 0xFF)
			out[pos+4] = byte(addr & 0xFF)
			out[pos+5] = byte(count)
			pos += 6

			if useRLE {
				for i := start; i < end; {
					px := readBE16(cRow, i*2, swapBytes)
					j := i + 1
					for j < end && (j-i) < 255 && readBE16(cRow, j*2, swapBytes) == px {
						j++
					}
					out[pos] = byte(j - i)
					out[pos+1] = byte((px >> 8) & 0xFF)
					out[pos+2] = byte(px & 0xFF)
					pos += 3
					i = j
				}
				copy(pRow[start*2:end*2], cRow[start*2:end*2])
			} else if swapBytes {
				for i := start; i < end; i++ {
					lo := cRow[i*2]
					hi := cRow[i*2+1]
					out[pos] = hi
					out[pos+1] = lo
					pos += 2
					pRow[i*2] = lo
					pRow[i*2+1] = hi
				}
			} else {
				copy(out[pos:pos+rawPayload], cRow[start*2:end*2])
				copy(pRow[start*2:end*2], cRow[start*2:end*2])
				pos += rawPayload
			}

			x = end
		}
	}

	if pos > 0 {
		out[pos] = 0xAF
		out[pos+1] = 0xA0
		pos += 2
	}
	return pos
}
