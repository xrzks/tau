package tool

import (
	"encoding/binary"
	"errors"
	"fmt"
)

// Orientation values follow EXIF tag 0x0112: 1 is the identity, 2-4 mirror,
// 5-8 rotate, and 5-8 swap width and height.
const (
	orientationMin = 1
	orientationMax = 8
)

// exifOrientation returns the EXIF orientation of a JPEG file, defaulting to 1
// when the file carries no EXIF block or no orientation tag. A malformed EXIF
// block is an error rather than a guess, because guessing could rotate a
// picture the wrong way.
func exifOrientation(data []byte) (int, error) {
	const (
		jpegSOI  = 0xFFD8
		jpegAPP1 = 0xFFE1
	)

	if len(data) < 4 || binary.BigEndian.Uint16(data) != jpegSOI {
		return 1, nil
	}

	// Walk the marker segments up to the start of scan, where the image data
	// begins. Only APP1 segments can carry Exif.
	for i := 2; i+4 <= len(data); {
		if data[i] != 0xFF {
			return 1, nil
		}
		marker := binary.BigEndian.Uint16(data[i:])
		// Standalone markers carry no length.
		if marker == 0xFFFF {
			i++
			continue
		}
		if marker == 0xFFDA || marker == 0xFFD9 {
			return 1, nil
		}
		length := int(binary.BigEndian.Uint16(data[i+2:]))
		if length < 2 || i+2+length > len(data) {
			return 1, fmt.Errorf("truncated JPEG segment at offset %d", i)
		}
		if marker == jpegAPP1 {
			seg := data[i+4 : i+2+length]
			if len(seg) >= 6 && string(seg[:4]) == "Exif" && seg[4] == 0 {
				return tiffOrientation(seg[6:])
			}
		}
		i += 2 + length
	}

	return 1, nil
}

// tiffOrientation reads the orientation tag from one TIFF-structured EXIF
// block, whose first byte begins the TIFF header.
func tiffOrientation(tiff []byte) (int, error) {
	if len(tiff) < 8 {
		return 0, errors.New("invalid EXIF metadata: short TIFF header")
	}

	var order binary.ByteOrder
	switch string(tiff[:2]) {
	case "II":
		order = binary.LittleEndian
	case "MM":
		order = binary.BigEndian
	default:
		return 0, errors.New("invalid EXIF metadata: unknown byte order")
	}
	if order.Uint16(tiff[2:]) != 42 {
		return 0, errors.New("invalid EXIF metadata: bad TIFF magic")
	}

	off := int(order.Uint32(tiff[4:]))
	if off < 8 || off+2 > len(tiff) {
		return 0, errors.New("invalid EXIF metadata: IFD offset out of range")
	}
	n := int(order.Uint16(tiff[off:]))
	if off+2+n*12 > len(tiff) {
		return 0, errors.New("invalid EXIF metadata: truncated IFD")
	}

	for k := 0; k < n; k++ {
		entry := tiff[off+2+k*12:]
		if order.Uint16(entry) != exifTagNumber {
			continue
		}
		// The orientation is one SHORT, stored inline in the value field.
		kind := order.Uint16(entry[2:])
		count := order.Uint32(entry[4:])
		if kind != 3 || count < 1 {
			return 0, fmt.Errorf("invalid EXIF metadata: orientation has type %d count %d", kind, count)
		}
		value := int(order.Uint16(entry[8:]))
		if value < orientationMin || value > orientationMax {
			return 0, fmt.Errorf("invalid EXIF metadata: orientation %d", value)
		}

		return value, nil
	}

	return 1, nil
}

// exifTagNumber is the orientation tag.
const exifTagNumber = 0x0112
