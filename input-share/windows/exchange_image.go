package main

import (
	"bytes"
	"encoding/binary"
	"errors"
	"image"
	"image/color"
	"image/png"
)

func validateExchangePNG(data []byte) error {
	if len(data) > clipboardImageLimit {
		return errors.New("image_limit")
	}
	cfg, err := png.DecodeConfig(bytes.NewReader(data))
	if err != nil || cfg.Width <= 0 || cfg.Height <= 0 || uint64(cfg.Width)*uint64(cfg.Height) > 32*1024*1024 {
		return errors.New("image_dimensions")
	}
	return nil
}
func exchangePNGToDIB(data []byte) ([]byte, error) {
	if err := validateExchangePNG(data); err != nil {
		return nil, err
	}
	im, err := png.Decode(bytes.NewReader(data))
	if err != nil {
		return nil, err
	}
	b := im.Bounds()
	w, h := b.Dx(), b.Dy()
	out := make([]byte, 124+w*h*4)
	binary.LittleEndian.PutUint32(out, 124)
	binary.LittleEndian.PutUint32(out[4:], uint32(w))
	binary.LittleEndian.PutUint32(out[8:], uint32(-int32(h)))
	binary.LittleEndian.PutUint16(out[12:], 1)
	binary.LittleEndian.PutUint16(out[14:], 32)
	binary.LittleEndian.PutUint32(out[16:], 3)
	for i, m := range []uint32{0xff0000, 0xff00, 0xff, 0xff000000, 0x73524742} {
		binary.LittleEndian.PutUint32(out[40+i*4:], m)
	}
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			c := color.NRGBAModel.Convert(im.At(x+b.Min.X, y+b.Min.Y)).(color.NRGBA)
			i := 124 + (y*w+x)*4
			out[i], out[i+1], out[i+2], out[i+3] = c.B, c.G, c.R, c.A
		}
	}
	return out, nil
}
func exchangeDIBToPNG(data []byte) ([]byte, error) {
	if len(data) < 40 {
		return nil, errors.New("dib_header")
	}
	header := int(binary.LittleEndian.Uint32(data))
	w := int(int32(binary.LittleEndian.Uint32(data[4:])))
	signedH := int(int32(binary.LittleEndian.Uint32(data[8:])))
	h := signedH
	if h < 0 {
		h = -h
	}
	bits := int(binary.LittleEndian.Uint16(data[14:]))
	compression := binary.LittleEndian.Uint32(data[16:])
	if (header != 40 && header != 108 && header != 124) || header > len(data) || binary.LittleEndian.Uint16(data[12:]) != 1 || w <= 0 || h <= 0 || uint64(w)*uint64(h) > 32*1024*1024 || (bits != 24 && bits != 32) || (compression != 0 && compression != 3) {
		return nil, errors.New("dib_unsupported")
	}
	start := header
	if compression == 3 {
		if header == 40 {
			start += 12
		}
		if start > len(data) {
			return nil, errors.New("dib_masks")
		}
		for i, mask := range []uint32{0xff0000, 0xff00, 0xff} {
			if binary.LittleEndian.Uint32(data[40+i*4:]) != mask {
				return nil, errors.New("dib_masks")
			}
		}
	}
	stride := ((w*bits + 31) / 32) * 4
	if int64(start)+int64(stride)*int64(h) > int64(len(data)) {
		return nil, errors.New("dib_size")
	}
	im := image.NewNRGBA(image.Rect(0, 0, w, h))
	hasAlpha := bits == 32 && header >= 108 && binary.LittleEndian.Uint32(data[52:]) == 0xff000000
	if bits == 32 {
		for y := 0; y < h && !hasAlpha; y++ {
			for x := 0; x < w; x++ {
				if data[start+y*stride+x*4+3] != 0 {
					hasAlpha = true
					break
				}
			}
		}
	}
	for y := 0; y < h; y++ {
		srcY := y
		if signedH > 0 {
			srcY = h - 1 - y
		}
		for x := 0; x < w; x++ {
			p := start + srcY*stride + x*(bits/8)
			a := uint8(255)
			if bits == 32 && hasAlpha {
				a = data[p+3]
			}
			im.SetNRGBA(x, y, color.NRGBA{data[p+2], data[p+1], data[p], a})
		}
	}
	var out bytes.Buffer
	err := png.Encode(&out, im)
	if out.Len() > clipboardImageLimit {
		return nil, errors.New("image_limit")
	}
	return out.Bytes(), err
}
