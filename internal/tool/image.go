package tool

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"image"
	"image/jpeg"
	"image/png"
	"strings"

	xdraw "golang.org/x/image/draw"

	"github.com/xrzks/tau/internal/core"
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

// imageWireLimit bounds one encoded payload. It is a variable so boundary tests
// can lower it instead of generating an 8 MiB fixture.
var imageWireLimit = core.MaxImageBytes

// errImageTooLarge reports an encoded payload over the wire limit.
var errImageTooLarge = errors.New("encoded image exceeds the byte limit")

var pngSignature = []byte{0x89, 'P', 'N', 'G', '\r', '\n', 0x1a, '\n'}

// detectImage classifies data by its bytes, never by its extension. ok reports a
// supported image; unsupported names a binary image format tau cannot decode.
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
// text that describes it. The original file is never written.
func readImage(ctx context.Context, path string, data []byte) (core.ToolOutput, error) {
	if err := ctx.Err(); err != nil {
		return core.ToolOutput{}, err
	}

	cfg, format, err := image.DecodeConfig(bytes.NewReader(data))
	if err != nil {
		return core.ToolOutput{}, fmt.Errorf("%s: corrupt or truncated %s image: %w", path, nameOf(format), err)
	}
	if format != "png" && format != "jpeg" {
		return core.ToolOutput{}, fmt.Errorf("%s: unsupported image format %q", path, format)
	}
	if cfg.Width <= 0 || cfg.Height <= 0 {
		return core.ToolOutput{}, fmt.Errorf("%s: image dimensions %dx%d are not positive", path, cfg.Width, cfg.Height)
	}
	if cfg.Width > maxImageSide || cfg.Height > maxImageSide {
		return core.ToolOutput{}, fmt.Errorf("%s: image is %dx%d; the limit is %d pixels per side", path, cfg.Width, cfg.Height, maxImageSide)
	}
	if int64(cfg.Width)*int64(cfg.Height) > maxImagePixels {
		return core.ToolOutput{}, fmt.Errorf("%s: image is %dx%d (%d pixels); the limit is %d pixels; reduce it outside tau", path, cfg.Width, cfg.Height, int64(cfg.Width)*int64(cfg.Height), maxImagePixels)
	}
	if format == "png" && isAPNG(data) {
		return core.ToolOutput{}, fmt.Errorf("%s: animated PNG is not supported", path)
	}

	orientation := 1
	if format == "jpeg" {
		if orientation, err = exifOrientation(data); err != nil {
			return core.ToolOutput{}, fmt.Errorf("%s: %w", path, err)
		}
	}

	if err := ctx.Err(); err != nil {
		return core.ToolOutput{}, err
	}

	img, decoded, err := image.Decode(bytes.NewReader(data))
	if err != nil {
		return core.ToolOutput{}, fmt.Errorf("%s: corrupt or truncated %s image: %w", path, nameOf(format), err)
	}
	if decoded != format {
		return core.ToolOutput{}, fmt.Errorf("%s: declared %s but decoded as %s", path, format, decoded)
	}
	if b := img.Bounds(); b.Dx() != cfg.Width || b.Dy() != cfg.Height {
		return core.ToolOutput{}, fmt.Errorf("%s: header says %dx%d but the decoded raster is %dx%d", path, cfg.Width, cfg.Height, b.Dx(), b.Dy())
	}

	rotated := orientation > 1
	if rotated {
		if err := ctx.Err(); err != nil {
			return core.ToolOutput{}, err
		}
		img = applyOrientation(img, orientation)
	}
	width, height := img.Bounds().Dx(), img.Bounds().Dy()

	resized := false
	if width > maxImageEdge || height > maxImageEdge {
		if err := ctx.Err(); err != nil {
			return core.ToolOutput{}, err
		}
		img, width, height = shrinkImage(img)
		resized = true
	}

	if err := ctx.Err(); err != nil {
		return core.ToolOutput{}, err
	}

	payload, err := encodeImage(format, img)
	if err != nil {
		if errors.Is(err, errImageTooLarge) {
			return core.ToolOutput{}, fmt.Errorf("%s: re-encoded image exceeds the %d byte limit; reduce the image's size or detail", path, imageWireLimit)
		}

		return core.ToolOutput{}, fmt.Errorf("%s: encode image: %w", path, err)
	}

	mime := core.MIMEPNG
	if format == "jpeg" {
		mime = core.MIMEJPEG
	}

	sum := sha256.Sum256(payload)
	part := core.ImagePart{
		Source:       path,
		MIME:         mime,
		SourceWidth:  cfg.Width,
		SourceHeight: cfg.Height,
		Width:        width,
		Height:       height,
		Bytes:        len(payload),
		SHA256:       hex.EncodeToString(sum[:]),
		Resized:      resized,
		Rotated:      rotated,
		Data:         payload,
	}

	return core.ToolOutput{Text: describeImage(part), Images: []core.ImagePart{part}}, nil
}

// describeImage is the one-line notice and result text for one image.
func describeImage(p core.ImagePart) string {
	var b strings.Builder
	_, _ = fmt.Fprintf(&b, "%s image: %dx%d", strings.ToUpper(nameOf(strings.TrimPrefix(p.MIME, "image/"))), p.SourceWidth, p.SourceHeight)
	if p.Width != p.SourceWidth || p.Height != p.SourceHeight {
		_, _ = fmt.Fprintf(&b, " -> %dx%d", p.Width, p.Height)
	}
	var notes []string
	if p.Rotated {
		notes = append(notes, "orientation corrected")
	}
	if p.Resized {
		notes = append(notes, "resized")
	}
	if len(notes) > 0 {
		b.WriteString("; " + strings.Join(notes, ", "))
	}
	_, _ = fmt.Fprintf(&b, "; source: %s", p.Source)

	return b.String()
}

func nameOf(format string) string {
	if format == "" {
		return "image"
	}

	return format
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
func encodeImage(format string, img image.Image) ([]byte, error) {
	w := &boundedBuffer{max: imageWireLimit}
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
