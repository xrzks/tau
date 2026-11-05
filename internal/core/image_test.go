package core

import "testing"

func TestValidateImagesAcceptsAWellFormedBatch(t *testing.T) {
	p := ImagePart{MIME: MIMEPNG, Width: 2, Height: 3, Bytes: 4, Data: make([]byte, 4)}
	if err := ValidateImages([]ImagePart{p}, ImageLimits{MaxImages: 1, MaxBytes: 4, MaxTotalBytes: 4}); err != nil {
		t.Fatalf("ValidateImages() = %v, want nil", err)
	}
	if err := ValidateImages(nil, ImageLimits{MaxImages: 1}); err != nil {
		t.Fatalf("ValidateImages() = %v, want nil for an empty batch", err)
	}
}

func TestValidateImagesRejectsMalformedParts(t *testing.T) {
	valid := ImagePart{MIME: MIMEJPEG, Width: 2, Height: 3, Bytes: 4, Data: make([]byte, 4)}
	mutate := map[string]func(p *ImagePart){
		"no payload":     func(p *ImagePart) { p.Data, p.Bytes = nil, 0 },
		"wrong bytes":    func(p *ImagePart) { p.Bytes = 5 },
		"unsupported":    func(p *ImagePart) { p.MIME = "image/gif" },
		"zero width":     func(p *ImagePart) { p.Width = 0 },
		"negative side":  func(p *ImagePart) { p.Height = -1 },
		"over the limit": func(p *ImagePart) { p.Data, p.Bytes = make([]byte, 5), 5 },
	}
	for name, apply := range mutate {
		t.Run(name, func(t *testing.T) {
			p := valid
			apply(&p)
			if err := ValidateImages([]ImagePart{p}, ImageLimits{MaxImages: 1, MaxBytes: 4}); err == nil {
				t.Fatal("the invalid image was accepted")
			}
		})
	}
}

func TestValidateImagesEnforcesTheBatchLimits(t *testing.T) {
	p := ImagePart{MIME: MIMEPNG, Width: 1, Height: 1, Bytes: 3, Data: make([]byte, 3)}
	if err := ValidateImages([]ImagePart{p, p}, ImageLimits{MaxImages: 1}); err == nil {
		t.Fatal("the image count was not bounded")
	}
	if err := ValidateImages([]ImagePart{p, p}, ImageLimits{MaxImages: 2, MaxTotalBytes: 5}); err == nil {
		t.Fatal("the batch byte total was not bounded")
	}
	if err := ValidateImages([]ImagePart{p, p}, ImageLimits{MaxImages: 2}); err != nil {
		t.Fatalf("ValidateImages() = %v, want nil with no total bound", err)
	}
}
