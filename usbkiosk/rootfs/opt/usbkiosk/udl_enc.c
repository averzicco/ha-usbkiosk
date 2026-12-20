#include <stdint.h>
#include <stddef.h>
#include <string.h>

static inline uint16_t read_be16(const uint8_t *p, int swap_bytes) {
    if (swap_bytes) {
        return ((uint16_t)p[1] << 8) | (uint16_t)p[0];
    }
    return ((uint16_t)p[0] << 8) | (uint16_t)p[1];
}

/*
 * Compare curr vs prev (width * height * 2 bytes, 16-bit RGB565).
 * Emits DisplayLink DL-1x5 commands into out_buf:
 *   - 0xAF 0x69 (RL16): when a changed span compresses smaller with RLE
 *   - 0xAF 0x68 (RAW16): otherwise
 * Updates prev in place for everything emitted, and terminates with 0xAF 0xA0.
 *
 * Returns bytes written to out_buf (0 if nothing changed).
 */
size_t udl_diff_encode(
    uint8_t *prev,
    const uint8_t *curr,
    int width,
    int height,
    int swap_bytes,
    uint8_t *out_buf,
    size_t out_cap
) {
    size_t pos = 0;
    const size_t stride = (size_t)width * 2;
    if (out_cap < 16) {
        return 0;
    }
    const size_t limit = out_cap - 2;

    for (int y = 0; y < height; y++) {
        size_t row_off = (size_t)y * stride;
        const uint8_t *c_row = curr + row_off;
        uint8_t *p_row = prev + row_off;

        if (memcmp(p_row, c_row, stride) == 0) {
            continue;
        }

        int x = 0;
        while (x < width) {
            while (x < width &&
                   p_row[x * 2] == c_row[x * 2] &&
                   p_row[x * 2 + 1] == c_row[x * 2 + 1]) {
                x++;
            }
            if (x >= width) {
                break;
            }

            int start = x;
            int end = x;
            while (x < width && (x - start) < 255) {
                if (p_row[x * 2] != c_row[x * 2] ||
                    p_row[x * 2 + 1] != c_row[x * 2 + 1]) {
                    x++;
                    end = x;
                } else {
                    int gap = 0;
                    while (x + gap < width && gap < 5 &&
                           p_row[(x + gap) * 2] == c_row[(x + gap) * 2] &&
                           p_row[(x + gap) * 2 + 1] == c_row[(x + gap) * 2 + 1]) {
                        gap++;
                    }
                    if (gap >= 5 || x + gap >= width || (x + gap - start) >= 255) {
                        break;
                    }
                    x += gap;
                }
            }

            int count = end - start;
            if (count <= 0) {
                continue;
            }
            if (count > 255) {
                count = 255;
                end = start + 255;
            }

            /* Measure RLE size vs Raw size for this span */
            size_t rle_runs = 0;
            for (int i = start; i < end; ) {
                uint16_t px = read_be16(c_row + i * 2, swap_bytes);
                int j = i + 1;
                while (j < end && (j - i) < 255 &&
                       read_be16(c_row + j * 2, swap_bytes) == px) {
                    j++;
                }
                rle_runs++;
                i = j;
            }

            size_t raw_payload = (size_t)count * 2;
            size_t rle_payload = rle_runs * 3;
            int use_rle = (rle_payload < raw_payload);
            size_t needed = 6 + (use_rle ? rle_payload : raw_payload);

            if (pos + needed > limit) {
                out_buf[pos++] = 0xAF;
                out_buf[pos++] = 0xA0;
                return pos;
            }

            uint32_t addr = (uint32_t)(row_off + (size_t)start * 2);
            out_buf[pos++] = 0xAF;
            out_buf[pos++] = use_rle ? 0x69 : 0x68;
            out_buf[pos++] = (uint8_t)((addr >> 16) & 0xFF);
            out_buf[pos++] = (uint8_t)((addr >> 8) & 0xFF);
            out_buf[pos++] = (uint8_t)(addr & 0xFF);
            out_buf[pos++] = (uint8_t)count;

            if (use_rle) {
                for (int i = start; i < end; ) {
                    uint16_t px = read_be16(c_row + i * 2, swap_bytes);
                    int j = i + 1;
                    while (j < end && (j - i) < 255 &&
                           read_be16(c_row + j * 2, swap_bytes) == px) {
                        j++;
                    }
                    out_buf[pos++] = (uint8_t)(j - i);
                    out_buf[pos++] = (uint8_t)((px >> 8) & 0xFF);
                    out_buf[pos++] = (uint8_t)(px & 0xFF);
                    i = j;
                }
                memcpy(p_row + start * 2, c_row + start * 2, (size_t)count * 2);
            } else if (swap_bytes) {
                for (int i = start; i < end; i++) {
                    uint8_t lo = c_row[i * 2];
                    uint8_t hi = c_row[i * 2 + 1];
                    out_buf[pos++] = hi;
                    out_buf[pos++] = lo;
                    p_row[i * 2] = lo;
                    p_row[i * 2 + 1] = hi;
                }
            } else {
                memcpy(out_buf + pos, c_row + start * 2, (size_t)count * 2);
                memcpy(p_row + start * 2, c_row + start * 2, (size_t)count * 2);
                pos += (size_t)count * 2;
            }

            x = end;
        }
    }

    if (pos > 0) {
        out_buf[pos++] = 0xAF;
        out_buf[pos++] = 0xA0;
    }
    return pos;
}
