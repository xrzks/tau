package openai

import "fmt"

// The MIME types an ImagePart may carry. Every other format is rejected before
// it reaches the wire.
const (
	MIMEPNG  = "image/png"
	MIMEJPEG = "image/jpeg"
)

// ValidateImages checks one batch of images before it goes on the wire: each
// payload is present and its metadata describes it, and the batch fits the
// provider's caps. This is the only place images are validated; the agent holds
// the session-wide account separately, and a tool that produced a malformed
// image fails the request instead of sending it.
func ValidateImages(images []ImagePart) error {
	if len(images) > MaxActiveImages {
		return fmt.Errorf("%d images in one batch; the limit is %d", len(images), MaxActiveImages)
	}
	total := 0
	for i, p := range images {
		if p.MIME != MIMEPNG && p.MIME != MIMEJPEG {
			return fmt.Errorf("image %d has unsupported MIME type %q", i+1, p.MIME)
		}
		if len(p.Data) == 0 {
			return fmt.Errorf("image %d has no payload", i+1)
		}
		if len(p.Data) > MaxImageBytes {
			return fmt.Errorf("image %d is %d bytes; the limit is %d", i+1, len(p.Data), MaxImageBytes)
		}
		if p.Width <= 0 || p.Height <= 0 {
			return fmt.Errorf("image %d has non-positive dimensions %dx%d", i+1, p.Width, p.Height)
		}
		total += len(p.Data)
	}
	if total > MaxActiveImageBytes {
		return fmt.Errorf("images total %d bytes; the limit is %d", total, MaxActiveImageBytes)
	}

	return nil
}
