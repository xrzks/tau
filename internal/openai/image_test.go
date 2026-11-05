package openai

import "testing"

func TestValidateImagesAcceptsAWellFormedBatch(t *testing.T) {
	p := ImagePart{MIME: MIMEPNG, Width: 2, Height: 3, Data: make([]byte, 4)}
	if err := ValidateImages([]ImagePart{p}); err != nil {
		t.Fatalf("ValidateImages() = %v, want nil", err)
	}
	if err := ValidateImages(nil); err != nil {
		t.Fatalf("ValidateImages() = %v, want nil for an empty batch", err)
	}
}

func TestValidateImagesRejectsMalformedParts(t *testing.T) {
	valid := ImagePart{MIME: MIMEJPEG, Width: 2, Height: 3, Data: make([]byte, 4)}
	mutate := map[string]func(p *ImagePart){
		"no payload":     func(p *ImagePart) { p.Data = nil },
		"unsupported":    func(p *ImagePart) { p.MIME = "image/gif" },
		"zero width":     func(p *ImagePart) { p.Width = 0 },
		"negative side":  func(p *ImagePart) { p.Height = -1 },
		"over the limit": func(p *ImagePart) { p.Data = make([]byte, MaxImageBytes+1) },
	}
	for name, apply := range mutate {
		t.Run(name, func(t *testing.T) {
			p := valid
			apply(&p)
			if err := ValidateImages([]ImagePart{p}); err == nil {
				t.Fatal("the invalid image was accepted")
			}
		})
	}
}

func TestValidateImagesEnforcesTheBatchLimits(t *testing.T) {
	p := ImagePart{MIME: MIMEPNG, Width: 1, Height: 1, Data: make([]byte, 3)}
	if err := ValidateImages(make([]ImagePart, MaxActiveImages+1)); err == nil {
		t.Fatal("the image count was not bounded")
	}
	total := MaxActiveImageBytes/2 + 1
	big := ImagePart{MIME: MIMEPNG, Width: 1, Height: 1, Data: make([]byte, total)}
	if err := ValidateImages([]ImagePart{big, big}); err == nil {
		t.Fatal("the batch byte total was not bounded")
	}
	if err := ValidateImages([]ImagePart{p, p}); err != nil {
		t.Fatalf("ValidateImages() = %v, want nil", err)
	}
}

func TestDescribeNamesTheFormatAndTheChange(t *testing.T) {
	cases := map[string]struct {
		part ImagePart
		want string
	}{
		"unchanged":     {ImagePart{MIME: MIMEPNG, SourceWidth: 4, SourceHeight: 3, Width: 4, Height: 3}, "PNG image: 4x3"},
		"resized":       {ImagePart{MIME: MIMEPNG, SourceWidth: 4000, SourceHeight: 3000, Width: 2048, Height: 1536}, "PNG image: 4000x3000 -> 2048x1536"},
		"rotated":       {ImagePart{MIME: MIMEJPEG, SourceWidth: 3, SourceHeight: 2, Width: 2, Height: 3, Rotated: true}, "JPEG image: 3x2 -> 2x3; orientation corrected"},
		"mirrored only": {ImagePart{MIME: MIMEJPEG, SourceWidth: 3, SourceHeight: 2, Width: 3, Height: 2, Rotated: true}, "JPEG image: 3x2; orientation corrected"},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			if got := tc.part.Describe(); got != tc.want {
				t.Fatalf("Describe() = %q, want %q", got, tc.want)
			}
		})
	}
}
