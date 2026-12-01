package tool

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"image"
	"image/jpeg"
	"image/png"

	xdraw "golang.org/x/image/draw"

	"github.com/xrzks/tau/internal/openai"
)

// Image processing limits. The source cap (maxFileBytes) applies before any of
// these: an image is read once and everything below works on those bytes.
const (
	// maxImagePixels bounds the raster a source may declare, before decode.
	maxImagePixels = 25_000_000
	// maxImageSide bounds one source side.
	maxImageSide = 8192
	// maxImageEdge caps the longest transmitted edge. The model needs no more,
	// and it stays below the provider's per-side limit in both its cases.
	maxImageEdge = 2048
	// jpegQuality is the fixed quality of a re-encoded JPEG.
	jpegQuality = 90
)

// errImageTooLarge reports an encoded payload over the wire limit.
var errImageTooLarge = errors.New("encoded image exceeds the byte limit")

var pngSignature = []byte{0x89, 'P', 'N', 'G', '\r', '\n', 0x1a, '\n'}

// detectImage classifies data by its bytes, never by its extension. ok reports a
// supported image; unsupported names a binary image format tau cannot decode.
// It is the one place a format is decided: the decode path never re-derives it.
func detectImage(data []byte) (format string, ok bool, unsupported string) {
	switch {
	case bytes.HasPrefix(data, pngSignature):
		return "png", true, ""
	case len(data) >= 3 && data[0] == 0xFF && data[1] == 0xD8 && data[2] == 0xFF:
		return "jpeg", true, ""
	case bytes.HasPrefix(data, []byte("GIF87a")), bytes.HasPrefix(data, []byte("GIF89a")):
		return "", false, "GIF"
	case len(data) >= 12 && string(data[:4]) == "RIFF" && string(data[8:12]) == "WEBP":
		return "", false, "WebP"
	case len(data) >= 14 && string(data[:2]) == "BM" && binary.LittleEndian.Uint32(data[6:]) == 0:
		return "", false, "BMP"
	case bytes.HasPrefix(data, []byte("II*\x00")), bytes.HasPrefix(data, []byte("MM\x00*")):
		return "", false, "TIFF"
	case len(data) >= 12 && string(data[4:8]) == "ftyp" && isHEIFBrand(string(data[8:12])):
		return "", false, "HEIC/AVIF"
	}

	return "", false, ""
}

// isHEIFBrand reports the ISO base media brands that carry still images.
func isHEIFBrand(brand string) bool {
	switch brand {
	case "heic", "heix", "hevc", "heim", "heis", "avif", "avis", "mif1", "msf1":
		return true
	}

	return false
}

// readImage turns one bounded file's bytes into a normalized image plus the
// text that describes it. format is detectImage's verdict, so the decoder is
// never asked what it is. wireLimit bounds one encoded payload; zero means
// openai.MaxImageBytes. The original file is never written.
func readImage(ctx context.Context, path, format string, data []byte, wireLimit int) (openai.ToolOutput, error) {
	if wireLimit <= 0 {
		wireLimit = openai.MaxImageBytes
	}
	if err := ctx.Err(); err != nil {
		return openai.ToolOutput{}, err
	}

	cfg, _, err := image.DecodeConfig(bytes.NewReader(data))
	if err != nil {
		return openai.ToolOutput{}, fmt.Errorf("failed to decode %s: corrupt or truncated %s image: %w", path, format, err)
	}
	if cfg.Width <= 0 || cfg.Height <= 0 {
		return openai.ToolOutput{}, fmt.Errorf("%s: image dimensions %dx%d are not positive", path, cfg.Width, cfg.Height)
	}
	if cfg.Width > maxImageSide || cfg.Height > maxImageSide {
		return openai.ToolOutput{}, fmt.Errorf("%s: image is %dx%d; the limit is %d pixels per side", path, cfg.Width, cfg.Height, maxImageSide)
	}
	if int64(cfg.Width)*int64(cfg.Height) > maxImagePixels {
		return openai.ToolOutput{}, fmt.Errorf("%s: image is %dx%d (%d pixels); the limit is %d pixels; reduce it outside tau", path, cfg.Width, cfg.Height, int64(cfg.Width)*int64(cfg.Height), maxImagePixels)
	}
	if format == "png" && isAPNG(data) {
		return openai.ToolOutput{}, fmt.Errorf("%s: animated PNG is not supported", path)
	}

	orientation := 1
	if format == "jpeg" {
		if orientation, err = exifOrientation(data); err != nil {
			return openai.ToolOutput{}, fmt.Errorf("failed to read orientation of %s: %w", path, err)
		}
	}

	if err := ctx.Err(); err != nil {
		return openai.ToolOutput{}, err
	}

	img, _, err := image.Decode(bytes.NewReader(data))
	if err != nil {
		return openai.ToolOutput{}, fmt.Errorf("failed to decode %s: corrupt or truncated %s image: %w", path, format, err)
	}

	rotated := orientation > 1
	if rotated {
		if err := ctx.Err(); err != nil {
			return openai.ToolOutput{}, err
		}
		img = applyOrientation(img, orientation)
	}
	width, height := img.Bounds().Dx(), img.Bounds().Dy()

	if width > maxImageEdge || height > maxImageEdge {
		if err := ctx.Err(); err != nil {
			return openai.ToolOutput{}, err
		}
		img, width, height = shrinkImage(img)
	}

	if err := ctx.Err(); err != nil {
		return openai.ToolOutput{}, err
	}

	payload, err := encodeImage(format, img, wireLimit)
	if err != nil {
		if errors.Is(err, errImageTooLarge) {
			return openai.ToolOutput{}, fmt.Errorf("%s: re-encoded image exceeds the %d byte limit; reduce the image's size or detail", path, wireLimit)
		}

		return openai.ToolOutput{}, fmt.Errorf("failed to encode image %s: %w", path, err)
	}

	mime := openai.MIMEPNG
	if format == "jpeg" {
		mime = openai.MIMEJPEG
	}

	part := openai.ImagePart{
		Source:       path,
		MIME:         mime,
		SourceWidth:  cfg.Width,
		SourceHeight: cfg.Height,
		Width:        width,
		Height:       height,
		Rotated:      rotated,
		Data:         payload,
	}

	return openai.ToolOutput{Text: part.Describe() + "; source: " + path, Images: []openai.ImagePart{part}}, nil
}

// applyOrientation rewrites a raster according to the EXIF orientation. The
// destination is mirrored or rotated so the transmitted picture is upright.
func applyOrientation(src image.Image, orientation int) image.Image {
	b := src.Bounds()
	w, h := b.Dx(), b.Dy()
	dw, dh := w, h
	if orientation >= 5 {
		dw, dh = h, w
	}

	dst := image.NewNRGBA(image.Rect(0, 0, dw, dh))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			var nx, ny int
			switch orientation {
			case 2:
				nx, ny = w-1-x, y
			case 3:
				nx, ny = w-1-x, h-1-y
			case 4:
				nx, ny = x, h-1-y
			case 5:
				nx, ny = y, x
			case 6:
				nx, ny = h-1-y, x
			case 7:
				nx, ny = h-1-y, w-1-x
			case 8:
				nx, ny = y, w-1-x
			default:
				nx, ny = x, y
			}
			dst.Set(nx, ny, src.At(b.Min.X+x, b.Min.Y+y))
		}
	}

	return dst
}

// shrinkImage scales a raster down so its longest edge is maxImageEdge, keeping
// the aspect ratio and never upscaling.
func shrinkImage(src image.Image) (image.Image, int, int) {
	b := src.Bounds()
	w, h := b.Dx(), b.Dy()
	var nw, nh int
	if w >= h {
		nw = maxImageEdge
		nh = scaledEdge(h, maxImageEdge, w)
	} else {
		nh = maxImageEdge
		nw = scaledEdge(w, maxImageEdge, h)
	}

	dst := image.NewNRGBA(image.Rect(0, 0, nw, nh))
	// CatmullRom is a fixed high-quality resampling filter and handles alpha
	// correctly.
	xdraw.CatmullRom.Scale(dst, dst.Bounds(), src, b, xdraw.Src, nil)

	return dst, nw, nh
}

// scaledEdge is floor(other * edge / longest), never below one pixel.
func scaledEdge(other, edge, longest int) int {
	n := int64(other) * int64(edge) / int64(longest)
	if n < 1 {
		return 1
	}

	return int(n)
}

// encodeImage re-encodes in the source's own format, bounded while writing so an
// oversized payload never grows a full buffer first.
func encodeImage(format string, img image.Image, wireLimit int) ([]byte, error) {
	w := &boundedBuffer{max: wireLimit}
	var err error
	switch format {
	case "jpeg":
		err = jpeg.Encode(w, img, &jpeg.Options{Quality: jpegQuality})
	default:
		err = png.Encode(w, img)
	}
	if err != nil {
		return nil, err
	}

	return w.buf.Bytes(), nil
}

// boundedBuffer refuses a write that would exceed max.
type boundedBuffer struct {
	buf bytes.Buffer
	max int
}

func (w *boundedBuffer) Write(p []byte) (int, error) {
	if w.buf.Len()+len(p) > w.max {
		return 0, errImageTooLarge
	}
	w.buf.Write(p)

	return len(p), nil
}

// isAPNG reports a PNG carrying an animation control chunk before its image
// data: only its first frame would be decoded, so it is rejected instead.
func isAPNG(data []byte) bool {
	if !bytes.HasPrefix(data, pngSignature) {
		return false
	}
	for i := 8; i+8 <= len(data); {
		n := int(binary.BigEndian.Uint32(data[i:]))
		kind := string(data[i+4 : i+8])
		switch kind {
		case "acTL":
			return true
		case "IDAT":
			return false
		}
		if n < 0 || i+12+n > len(data) || i+12+n <= i {
			return false
		}
		i += 12 + n
	}

	return false
}
