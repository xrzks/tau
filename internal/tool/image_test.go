package tool

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"hash/crc32"
	"image"
	"image/color"
	"image/jpeg"
	"image/png"
	"math/rand"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/xrzks/tau/internal/openai"
)

// imageFile writes payload under name and returns its path.
func imageFile(t *testing.T, name string, payload []byte) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), name)
	if err := os.WriteFile(path, payload, 0o644); err != nil {
		t.Fatal(err)
	}

	return path
}

func encodePNG(t *testing.T, img image.Image) []byte {
	t.Helper()
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}

	return buf.Bytes()
}

func encodeJPEG(t *testing.T, img image.Image) []byte {
	t.Helper()
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, img, &jpeg.Options{Quality: 95}); err != nil {
		t.Fatal(err)
	}

	return buf.Bytes()
}

// runRead returns the output of one read call and fails on a missing path.
func runRead(t *testing.T, path string, extra string) (openai.ToolOutput, error) {
	t.Helper()
	args := fmt.Sprintf(`{"path":%q%s}`, path, extra)

	return (Read{}).Run(context.Background(), []byte(args))
}

func mustReadImage(t *testing.T, path string) openai.ToolOutput {
	t.Helper()
	out, err := runRead(t, path, "")
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	if len(out.Images) != 1 {
		t.Fatalf("images = %d, want one", len(out.Images))
	}

	return out
}

func TestReadPNGReturnsPixels(t *testing.T) {
	src := image.NewNRGBA(image.Rect(0, 0, 4, 3))
	for y := 0; y < 3; y++ {
		for x := 0; x < 4; x++ {
			src.Set(x, y, color.NRGBA{R: uint8(x * 60), G: uint8(y * 80), B: 17, A: 255})
		}
	}
	path := imageFile(t, "shot.png", encodePNG(t, src))

	out := mustReadImage(t, path)
	part := out.Images[0]
	if part.MIME != "image/png" || part.Width != 4 || part.Height != 3 || part.SourceWidth != 4 || part.SourceHeight != 3 {
		t.Fatalf("metadata = %+v", part)
	}
	if part.Source != path {
		t.Fatalf("metadata = %+v", part)
	}
	if part.Rotated {
		t.Fatalf("flags = %+v, want none", part)
	}
	if want := fmt.Sprintf("PNG image: 4x3; source: %s", path); out.Text != want {
		t.Fatalf("text = %q, want %q", out.Text, want)
	}

	got, err := png.Decode(bytes.NewReader(part.Data))
	if err != nil {
		t.Fatalf("payload: %v", err)
	}
	for y := 0; y < 3; y++ {
		for x := 0; x < 4; x++ {
			if c := color.NRGBAModel.Convert(got.At(x, y)).(color.NRGBA); c != src.NRGBAAt(x, y) {
				t.Fatalf("pixel %d,%d = %+v, want %+v", x, y, c, src.NRGBAAt(x, y))
			}
		}
	}
}

func TestReadJPEGReturnsPixels(t *testing.T) {
	src := image.NewRGBA(image.Rect(0, 0, 64, 32))
	for y := 0; y < 32; y++ {
		for x := 0; x < 64; x++ {
			src.Set(x, y, color.RGBA{R: 200, G: 40, B: 40, A: 255})
		}
	}
	path := imageFile(t, "shot.jpeg", encodeJPEG(t, src))

	out := mustReadImage(t, path)
	part := out.Images[0]
	if part.MIME != "image/jpeg" || part.Width != 64 || part.Height != 32 {
		t.Fatalf("metadata = %+v", part)
	}
	got, err := jpeg.Decode(bytes.NewReader(part.Data))
	if err != nil {
		t.Fatalf("payload: %v", err)
	}
	if c := got.At(32, 16); c.(color.YCbCr).Y > 150 {
		t.Fatalf("pixel = %+v, want the red block", c)
	}
}

// Detection follows bytes, not the extension, in both directions.
func TestImageDetectionIgnoresExtension(t *testing.T) {
	src := image.NewNRGBA(image.Rect(0, 0, 2, 2))
	pngPath := imageFile(t, "actually-an-image.txt", encodePNG(t, src))
	part := mustReadImage(t, pngPath).Images[0]
	if part.MIME != "image/png" {
		t.Fatalf("MIME = %q", part.MIME)
	}

	jpegPath := imageFile(t, "no extension", encodeJPEG(t, src))
	if part := mustReadImage(t, jpegPath).Images[0]; part.MIME != "image/jpeg" {
		t.Fatalf("MIME = %q", part.MIME)
	}

	text := imageFile(t, "actually-text.png", []byte("hello\nworld\n"))
	out, err := runRead(t, text, "")
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	if len(out.Images) != 0 || out.Text != "1\thello\n2\tworld\n" {
		t.Fatalf("output = %+v, want numbered text", out)
	}
}

func TestCorruptImagesFail(t *testing.T) {
	valid := encodePNG(t, image.NewNRGBA(image.Rect(0, 0, 8, 8)))
	for _, tc := range []struct {
		name    string
		payload []byte
	}{
		{"signature only", append([]byte{}, pngSignature...)},
		{"truncated", valid[:len(valid)/2]},
		{"jpeg truncated", encodeJPEG(t, image.NewRGBA(image.Rect(0, 0, 8, 8)))[:10]},
	} {
		t.Run(tc.name, func(t *testing.T) {
			path := imageFile(t, "broken.png", tc.payload)
			out, err := runRead(t, path, "")
			if err == nil {
				t.Fatalf("output = %+v, want an error", out)
			}
			if out.Text != "" || len(out.Images) != 0 {
				t.Fatalf("output = %+v, want nothing", out)
			}
			if !strings.Contains(err.Error(), "corrupt") && !strings.Contains(err.Error(), "truncated") {
				t.Fatalf("error = %v, want a decoding error", err)
			}
		})
	}
}

func TestUnsupportedImageFormatsAreNamed(t *testing.T) {
	for _, tc := range []struct {
		payload []byte
		want    string
	}{
		{append([]byte("GIF89a"), make([]byte, 32)...), "GIF"},
		{append(append([]byte("RIFF"), make([]byte, 4)...), append([]byte("WEBP"), make([]byte, 16)...)...), "WebP"},
		{append([]byte("BM"), append(make([]byte, 4), make([]byte, 16)...)...), "BMP"},
		{append([]byte("II*\x00"), make([]byte, 16)...), "TIFF"},
		{append([]byte{0, 0, 0, 0x18}, append([]byte("ftypheic"), make([]byte, 16)...)...), "HEIC/AVIF"},
	} {
		path := imageFile(t, "unsupported", tc.payload)
		_, err := runRead(t, path, "")
		if err == nil || !strings.Contains(err.Error(), tc.want) || !strings.Contains(err.Error(), "only PNG and JPEG") {
			t.Fatalf("%s: error = %v", tc.want, err)
		}
	}
}

func TestAPNGIsRejected(t *testing.T) {
	valid := encodePNG(t, image.NewNRGBA(image.Rect(0, 0, 4, 4)))
	// Insert an animation control chunk right after IHDR.
	ihdrEnd := 8 + 8 + 13 + 4
	chunk := make([]byte, 20)
	binary.BigEndian.PutUint32(chunk, 8)
	copy(chunk[4:], "acTL")
	animated := append(append(append([]byte{}, valid[:ihdrEnd]...), chunk...), valid[ihdrEnd:]...)

	path := imageFile(t, "anim.png", animated)
	_, err := runRead(t, path, "")
	if err == nil || !strings.Contains(err.Error(), "animated PNG") {
		t.Fatalf("error = %v, want animated PNG rejection", err)
	}
}

func TestSVGStaysText(t *testing.T) {
	svg := []byte("<svg xmlns=\"http://www.w3.org/2000/svg\"><rect width=\"1\" height=\"1\"/></svg>\n")
	path := imageFile(t, "drawing.svg", svg)

	out, err := runRead(t, path, "")
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	if len(out.Images) != 0 || !strings.Contains(out.Text, "1\t<svg") {
		t.Fatalf("output = %+v, want numbered text", out)
	}
}

func TestImagePagingArgumentsAreRejected(t *testing.T) {
	path := imageFile(t, "shot.png", encodePNG(t, image.NewNRGBA(image.Rect(0, 0, 4, 4))))
	for _, extra := range []string{`,"offset":0`, `,"offset":1`, `,"limit":0`, `,"limit":10`, `,"offset":null`, `,"limit":null`} {
		_, err := runRead(t, path, extra)
		if err == nil || !strings.Contains(err.Error(), "cannot be paged") {
			t.Fatalf("%s: error = %v, want a paging error", extra, err)
		}
	}

	// The same arguments keep their text meaning.
	text := imageFile(t, "file.txt", []byte("a\nb\nc\n"))
	out, err := runRead(t, text, `,"offset":0,"limit":null`)
	if err != nil || out.Text != "1\ta\n2\tb\n3\tc\n" {
		t.Fatalf("text read = %+v, %v", out, err)
	}
}

func TestImageResizePreservesAspectRatio(t *testing.T) {
	wide := image.NewNRGBA(image.Rect(0, 0, 4096, 1))
	path := imageFile(t, "wide.png", encodePNG(t, wide))
	out := mustReadImage(t, path)
	if part := out.Images[0]; part.Width != 2048 || part.Height != 1 || !strings.Contains(out.Text, "4096x1 -> 2048x1") {
		t.Fatalf("metadata = %+v, want 2048x1 resized", part)
	}

	tall := image.NewNRGBA(image.Rect(0, 0, 1, 4096))
	path = imageFile(t, "tall.png", encodePNG(t, tall))
	out = mustReadImage(t, path)
	if part := out.Images[0]; part.Width != 1 || part.Height != 2048 || !strings.Contains(out.Text, "1x4096 -> 1x2048") {
		t.Fatalf("metadata = %+v, want 1x2048 resized", part)
	}
}

func TestSmallImagesAreNotUpscaled(t *testing.T) {
	path := imageFile(t, "small.png", encodePNG(t, image.NewNRGBA(image.Rect(0, 0, 100, 50))))
	part := mustReadImage(t, path).Images[0]
	if part.Width != 100 || part.Height != 50 {
		t.Fatalf("metadata = %+v, want an untouched 100x50", part)
	}
}

func TestImageDimensionLimitsApplyBeforeDecode(t *testing.T) {
	for _, tc := range []struct {
		name string
		w, h uint32
		want string
	}{
		{"side", 8193, 10, "limit is 8192 pixels per side"},
		{"pixels", 5000, 5001, "the limit is 25000000 pixels"},
		{"overflow", 65535, 65535, "limit is 8192 pixels per side"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			path := imageFile(t, "huge.png", pngHeader(tc.w, tc.h))
			_, err := runRead(t, path, "")
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("error = %v, want %q", err, tc.want)
			}
		})
	}
}

// pngHeader is a valid PNG signature and IHDR with the given dimensions and no
// image data: enough for DecodeConfig, never enough to decode.
func pngHeader(w, h uint32) []byte {
	ihdr := make([]byte, 13)
	binary.BigEndian.PutUint32(ihdr[0:], w)
	binary.BigEndian.PutUint32(ihdr[4:], h)
	ihdr[8] = 8 // bit depth
	ihdr[9] = 6 // colour type RGBA
	chunk := func(kind string, data []byte) []byte {
		out := make([]byte, 0, len(data)+12)
		var n [4]byte
		binary.BigEndian.PutUint32(n[:], uint32(len(data)))
		out = append(out, n[:]...)
		out = append(out, kind...)
		out = append(out, data...)
		crc := crc32.NewIEEE()
		_, _ = crc.Write([]byte(kind))
		_, _ = crc.Write(data)
		var sum [4]byte
		binary.BigEndian.PutUint32(sum[:], crc.Sum32())
		out = append(out, sum[:]...)

		return out
	}

	return append(append(append([]byte{}, pngSignature...), chunk("IHDR", ihdr)...), chunk("IEND", nil)...)
}

func TestImageAlphaIsPreserved(t *testing.T) {
	src := image.NewNRGBA(image.Rect(0, 0, 4, 4))
	src.Set(0, 0, color.NRGBA{R: 10, G: 20, B: 30, A: 0})
	src.Set(3, 3, color.NRGBA{R: 40, G: 50, B: 60, A: 128})
	path := imageFile(t, "alpha.png", encodePNG(t, src))

	part := mustReadImage(t, path).Images[0]
	got, err := png.Decode(bytes.NewReader(part.Data))
	if err != nil {
		t.Fatal(err)
	}
	if c := color.NRGBAModel.Convert(got.At(0, 0)).(color.NRGBA); c.A != 0 {
		t.Fatalf("transparent pixel = %+v, want alpha 0", c)
	}
	if c := color.NRGBAModel.Convert(got.At(3, 3)).(color.NRGBA); c.A != 128 {
		t.Fatalf("partial pixel = %+v, want alpha 128", c)
	}
}

func TestEncodedImageLimitIsEnforced(t *testing.T) {
	t.Parallel()
	// The limit is lowered for this reader instead of generating a payload over
	// the real one: what is asserted is the bound and the error, not the fixture.
	rng := rand.New(rand.NewSource(1))
	src := image.NewNRGBA(image.Rect(0, 0, 64, 64))
	for i := range src.Pix {
		src.Pix[i] = uint8(rng.Intn(256))
	}
	path := imageFile(t, "noise.png", encodePNG(t, src))

	args := []byte(fmt.Sprintf(`{"path":%q}`, path))
	_, err := (Read{wireLimit: 1000}).Run(context.Background(), args)
	if err == nil || !strings.Contains(err.Error(), "byte limit") || !strings.Contains(err.Error(), "reduce") {
		t.Fatalf("error = %v, want an actionable encoded-size error", err)
	}
}

// A header inside the limits reaches decoding, which is what proves the limits
// themselves are not the rejection.
func TestImageLimitsAcceptTheirBoundary(t *testing.T) {
	for _, tc := range []struct {
		name string
		w, h uint32
	}{
		{"side at the limit", 8192, 1},
		{"pixels at the limit", 5000, 5000},
	} {
		t.Run(tc.name, func(t *testing.T) {
			path := imageFile(t, "boundary.png", pngHeader(tc.w, tc.h))
			_, err := runRead(t, path, "")
			if err == nil {
				t.Fatal("a header with no image data decoded")
			}
			if !strings.Contains(err.Error(), "corrupt or truncated") {
				t.Fatalf("error = %v, want a decode error, not a rejection at the boundary", err)
			}
		})
	}
}

func TestBoundedBufferStopsAtTheLimit(t *testing.T) {
	w := &boundedBuffer{max: 10}
	if _, err := w.Write(make([]byte, 10)); err != nil {
		t.Fatalf("exact limit: %v", err)
	}
	if _, err := w.Write([]byte("x")); !errors.Is(err, errImageTooLarge) {
		t.Fatalf("over limit: %v", err)
	}
	if w.buf.Len() != 10 {
		t.Fatalf("buffer = %d bytes, want 10", w.buf.Len())
	}
}

func TestCancelledImageReadAttachesNothing(t *testing.T) {
	path := imageFile(t, "shot.png", encodePNG(t, image.NewNRGBA(image.Rect(0, 0, 32, 32))))
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	out, err := (Read{}).Run(ctx, []byte(fmt.Sprintf(`{"path":%q}`, path)))
	if err == nil {
		t.Fatalf("output = %+v, want a cancellation error", out)
	}
	if len(out.Images) != 0 {
		t.Fatalf("images = %d, want none", len(out.Images))
	}
}

func TestImageSourceByteCapApplies(t *testing.T) {
	path := imageFile(t, "big.png", append(encodePNG(t, image.NewNRGBA(image.Rect(0, 0, 4, 4))), make([]byte, maxFileBytes)...))
	if _, err := runRead(t, path, ""); err == nil || !strings.Contains(err.Error(), "limit") {
		t.Fatalf("error = %v, want the source byte limit", err)
	}
}

// exifTIFF builds a little-endian TIFF block with one orientation entry, plus
// trailing bytes that stand in for private metadata.
func exifTIFF(orientation, kind uint16) []byte {
	b := make([]byte, 26)
	copy(b, "II")
	binary.LittleEndian.PutUint16(b[2:], 42)
	binary.LittleEndian.PutUint32(b[4:], 8)
	binary.LittleEndian.PutUint16(b[8:], 1) // one entry
	binary.LittleEndian.PutUint16(b[10:], 0x0112)
	binary.LittleEndian.PutUint16(b[12:], kind)
	binary.LittleEndian.PutUint32(b[14:], 1)
	binary.LittleEndian.PutUint16(b[18:], orientation)
	// Next IFD offset stays zero.

	return append(b, []byte("SECRETGPS")...)
}

// withExif inserts an Exif APP1 segment directly after the JPEG's SOI.
func withExif(jpegData []byte, tiff []byte) []byte {
	payload := append([]byte("Exif\x00\x00"), tiff...)
	seg := make([]byte, 4, 4+len(payload))
	seg[0], seg[1] = 0xFF, 0xE1
	binary.BigEndian.PutUint16(seg[2:], uint16(len(payload)+2))
	seg = append(seg, payload...)

	out := append([]byte{}, jpegData[:2]...)

	return append(append(out, seg...), jpegData[2:]...)
}

// quadrant builds a 64x64 JPEG with four distinct grey quadrants.
func quadrantImage(t *testing.T) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, 64, 64))
	values := [4]uint8{0, 85, 170, 255}
	for y := 0; y < 64; y++ {
		for x := 0; x < 64; x++ {
			v := values[(y/32)*2+x/32]
			img.Set(x, y, color.RGBA{R: v, G: v, B: v, A: 255})
		}
	}

	return encodeJPEG(t, img)
}

func TestExifOrientationIsApplied(t *testing.T) {
	const size = 64
	values := [4]uint8{0, 85, 170, 255}
	source := func(x, y int) uint8 { return values[(y/(size/2))*2+x/(size/2)] }

	for orientation := 1; orientation <= 8; orientation++ {
		t.Run(fmt.Sprintf("orientation %d", orientation), func(t *testing.T) {
			path := imageFile(t, "oriented.jpg", withExif(quadrantImage(t), exifTIFF(uint16(orientation), 3)))
			part := mustReadImage(t, path).Images[0]

			got, err := jpeg.Decode(bytes.NewReader(part.Data))
			if err != nil {
				t.Fatalf("payload: %v", err)
			}
			if b := got.Bounds(); b.Dx() != size || b.Dy() != size {
				t.Fatalf("dimensions = %dx%d", b.Dx(), b.Dy())
			}
			if wantRotated := orientation > 1; part.Rotated != wantRotated {
				t.Fatalf("rotated = %v, want %v", part.Rotated, wantRotated)
			}
			for _, d := range [][2]int{{16, 16}, {48, 16}, {16, 48}, {48, 48}} {
				dx, dy := d[0], d[1]
				var sx, sy int
				switch orientation {
				case 2:
					sx, sy = size-1-dx, dy
				case 3:
					sx, sy = size-1-dx, size-1-dy
				case 4:
					sx, sy = dx, size-1-dy
				case 5:
					sx, sy = dy, dx
				case 6:
					sx, sy = dy, size-1-dx
				case 7:
					sx, sy = size-1-dy, size-1-dx
				case 8:
					sx, sy = size-1-dy, dx
				default:
					sx, sy = dx, dy
				}
				want := source(sx, sy)
				gotY := got.At(dx, dy).(color.YCbCr).Y
				if diff := int(gotY) - int(want); diff > 20 || diff < -20 {
					t.Fatalf("pixel %d,%d = %d, want about %d (source %d,%d)", dx, dy, gotY, want, sx, sy)
				}
			}
		})
	}
}

func TestExifOrientationSwapsDimensions(t *testing.T) {
	img := image.NewRGBA(image.Rect(0, 0, 64, 32))
	path := imageFile(t, "rotated.jpg", withExif(encodeJPEG(t, img), exifTIFF(6, 3)))

	part := mustReadImage(t, path).Images[0]
	if part.SourceWidth != 64 || part.SourceHeight != 32 {
		t.Fatalf("source dimensions = %dx%d", part.SourceWidth, part.SourceHeight)
	}
	if part.Width != 32 || part.Height != 64 {
		t.Fatalf("transmitted dimensions = %dx%d, want 32x64", part.Width, part.Height)
	}
}

func TestMalformedExifFails(t *testing.T) {
	for _, tc := range []struct {
		name string
		tiff []byte
	}{
		{"bad orientation", exifTIFF(9, 3)},
		{"wrong type", exifTIFF(6, 4)},
		{"short header", []byte("II")},
		{"unknown byte order", append([]byte("XX"), make([]byte, 16)...)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			path := imageFile(t, "bad.jpg", withExif(quadrantImage(t), tc.tiff))
			if _, err := runRead(t, path, ""); err == nil || !strings.Contains(err.Error(), "EXIF") {
				t.Fatalf("error = %v, want an EXIF error", err)
			}
		})
	}
}

func TestImageMetadataIsNotForwarded(t *testing.T) {
	path := imageFile(t, "private.jpg", withExif(quadrantImage(t), exifTIFF(1, 3)))
	part := mustReadImage(t, path).Images[0]
	for _, marker := range []string{"Exif", "SECRETGPS"} {
		if bytes.Contains(part.Data, []byte(marker)) {
			t.Fatalf("payload still carries %q", marker)
		}
	}
}

func FuzzImageDetection(f *testing.F) {
	var pngBuf, jpegBuf bytes.Buffer
	_ = png.Encode(&pngBuf, image.NewNRGBA(image.Rect(0, 0, 2, 2)))
	_ = jpeg.Encode(&jpegBuf, image.NewRGBA(image.Rect(0, 0, 2, 2)), nil)
	f.Add(pngBuf.Bytes())
	f.Add(jpegBuf.Bytes())
	f.Add(withExif(jpegBuf.Bytes(), exifTIFF(6, 3)))
	f.Add([]byte("GIF89a"))
	f.Add([]byte("not an image"))
	f.Fuzz(func(t *testing.T, data []byte) {
		_, _, _ = detectImage(data)
		_, _ = exifOrientation(data)
		_ = isAPNG(data)
	})
}

// BenchmarkReadImageWorstAccepted decodes the largest accepted source and
// normalizes it, which is the peak of the pipeline.
func BenchmarkReadImageWorstAccepted(b *testing.B) {
	img := image.NewNRGBA(image.Rect(0, 0, 5000, 5000))
	for y := 0; y < 5000; y++ {
		for x := 0; x < 5000; x++ {
			img.SetNRGBA(x, y, color.NRGBA{R: uint8(x), G: uint8(y), B: uint8(x ^ y), A: 255})
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		b.Fatal(err)
	}
	data := buf.Bytes()
	b.ReportAllocs()
	b.SetBytes(int64(len(data)))
	b.ResetTimer()

	for i := 0; i < b.N; i++ {
		out, err := readImage(context.Background(), "/tmp/large.png", "png", data, 0)
		if err != nil {
			b.Fatal(err)
		}
		if len(out.Images) != 1 || out.Images[0].Width != maxImageEdge {
			b.Fatal("the benchmark no longer exercises resizing")
		}
	}
}

// BenchmarkEncodeImageWorstEncoded encodes noise at the transmitted edge, the
// case that reaches the encoded-size cap first.
func BenchmarkEncodeImageWorstEncoded(b *testing.B) {
	rng := rand.New(rand.NewSource(1))
	img := image.NewNRGBA(image.Rect(0, 0, maxImageEdge, maxImageEdge))
	for i := range img.Pix {
		img.Pix[i] = uint8(rng.Intn(256))
	}
	b.ReportAllocs()
	b.ResetTimer()

	for i := 0; i < b.N; i++ {
		// Noise at this size is expected to reach the cap: the benchmark measures
		// the bounded encoder, including its refusal.
		if _, err := encodeImage("png", img, openai.MaxImageBytes); err != nil && !errors.Is(err, errImageTooLarge) {
			b.Fatal(err)
		}
	}
}
