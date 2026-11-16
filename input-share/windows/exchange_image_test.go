package main

import (
	"bytes"
	"encoding/binary"
	"image"
	"image/color"
	"image/png"
	"testing"
)

func TestExchangeImageDIBRoundTripPreservesAlphaAndPixels(t *testing.T) {
	source := image.NewNRGBA(image.Rect(0, 0, 2, 2))
	source.SetNRGBA(0, 0, color.NRGBA{255, 10, 5, 128})
	source.SetNRGBA(1, 0, color.NRGBA{1, 2, 3, 0})
	source.SetNRGBA(0, 1, color.NRGBA{40, 50, 60, 255})
	source.SetNRGBA(1, 1, color.NRGBA{20, 30, 40, 70})
	var encoded bytes.Buffer
	png.Encode(&encoded, source)
	dib, err := exchangePNGToDIB(encoded.Bytes())
	if err != nil {
		t.Fatal(err)
	}
	result, err := exchangeDIBToPNG(dib)
	if err != nil {
		t.Fatal(err)
	}
	decoded, err := png.Decode(bytes.NewReader(result))
	if err != nil {
		t.Fatal(err)
	}
	for y := 0; y < 2; y++ {
		for x := 0; x < 2; x++ {
			got := color.NRGBAModel.Convert(decoded.At(x, y)).(color.NRGBA)
			want := source.NRGBAAt(x, y)
			if got != want {
				t.Fatalf("pixel %d,%d: %v != %v", x, y, got, want)
			}
		}
	}
}
func TestExchangeImageRejectsHostileDimensionsAndHeaders(t *testing.T) {
	for _, header := range []uint32{0, 1, 41, 60, 124} {
		data := make([]byte, 41)
		binary.LittleEndian.PutUint32(data, header)
		binary.LittleEndian.PutUint32(data[4:], 0x7fffffff)
		binary.LittleEndian.PutUint32(data[8:], 0x7fffffff)
		binary.LittleEndian.PutUint16(data[14:], 32)
		binary.LittleEndian.PutUint32(data[16:], 3)
		if _, err := exchangeDIBToPNG(data); err == nil {
			t.Fatalf("hostile DIB accepted: header=%d", header)
		}
	}
}

func TestExchangeImageFullyTransparentDIBKeepsAlpha(t *testing.T) {
	source := image.NewNRGBA(image.Rect(0, 0, 1, 1))
	source.SetNRGBA(0, 0, color.NRGBA{R: 200, G: 100, B: 50, A: 0})
	var encoded bytes.Buffer
	png.Encode(&encoded, source)
	dib, err := exchangePNGToDIB(encoded.Bytes())
	if err != nil {
		t.Fatal(err)
	}
	result, err := exchangeDIBToPNG(dib)
	if err != nil {
		t.Fatal(err)
	}
	im, err := png.Decode(bytes.NewReader(result))
	if err != nil {
		t.Fatal(err)
	}
	if _, _, _, a := im.At(0, 0).RGBA(); a != 0 {
		t.Fatal("fully transparent image became opaque")
	}
}
