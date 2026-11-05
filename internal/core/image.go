package core

import "fmt"

// The MIME types an ImagePart may carry. Every other format is rejected before
// it reaches the history or the wire.
const (
	MIMEPNG  = "image/png"
	MIMEJPEG = "image/jpeg"
)

// ImageLimits is the budget ValidateImages applies to one batch of images. The
// callers differ in which account they hold: a tool result bounds its own
// payloads, a request bounds the whole message. A zero field skips that check,
// for a caller that accounts for the rest of the history itself.
type ImageLimits struct {
	// MaxImages bounds how many parts the batch may hold.
	MaxImages int
	// MaxBytes bounds one encoded payload.
	MaxBytes int
	// MaxTotalBytes bounds the encoded payloads together.
	MaxTotalBytes int
}

// ValidateImages checks that each payload is present and that its metadata
// describes it. A payload is never reconstructed from its source path.
func ValidateImages(images []ImagePart, limits ImageLimits) error {
	if limits.MaxImages > 0 && len(images) > limits.MaxImages {
		return fmt.Errorf("%d images in one batch; the limit is %d", len(images), limits.MaxImages)
	}
	total := 0
	for i, p := range images {
		if p.MIME != MIMEPNG && p.MIME != MIMEJPEG {
			return fmt.Errorf("image %d has unsupported MIME type %q", i+1, p.MIME)
		}
		if len(p.Data) == 0 {
			return fmt.Errorf("image %d has no payload", i+1)
		}
		if p.Bytes != len(p.Data) {
			return fmt.Errorf("image %d says %d bytes but carries %d", i+1, p.Bytes, len(p.Data))
		}
		if limits.MaxBytes > 0 && len(p.Data) > limits.MaxBytes {
			return fmt.Errorf("image %d is %d bytes; the limit is %d", i+1, len(p.Data), limits.MaxBytes)
		}
		if p.Width <= 0 || p.Height <= 0 {
			return fmt.Errorf("image %d has non-positive dimensions %dx%d", i+1, p.Width, p.Height)
		}
		total += len(p.Data)
	}
	if limits.MaxTotalBytes > 0 && total > limits.MaxTotalBytes {
		return fmt.Errorf("images total %d bytes; the limit is %d", total, limits.MaxTotalBytes)
	}

	return nil
}
