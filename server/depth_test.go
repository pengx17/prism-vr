package main

import (
	"math"
	"testing"
)

func makeSyntheticSBSFrame(w, h, shiftPx int) []byte {
	buf := make([]byte, w*h)
	eyeW := w / 2
	for y := 0; y < h; y++ {
		for x := 0; x < eyeW; x++ {
			v := uint8(128 + int(60*math.Sin(float64(x)*0.27)+40*math.Cos(float64(y)*0.19+float64(x)*0.11)))
			buf[y*w+x] = v
			rx := x - shiftPx
			if rx >= 0 && rx < eyeW {
				buf[y*w+eyeW+rx] = v
			}
		}
	}
	return buf
}

func TestEstimateStereoDepthMeters(t *testing.T) {
	nearBuf := makeSyntheticSBSFrame(384, 192, 6)
	dNear, ok := estimateStereoDepthMeters(nearBuf, 384, 192, 1)
	if !ok {
		t.Fatal("expected valid near stereo depth")
	}
	wantNear := disparityToMetersVR180(6, 192)
	if math.Abs(dNear-wantNear) > 0.08 {
		t.Fatalf("near depth = %.3f, want ~%.3f", dNear, wantNear)
	}

	farBuf := makeSyntheticSBSFrame(384, 192, 1)
	dFar, ok := estimateStereoDepthMeters(farBuf, 384, 192, 1)
	if !ok {
		t.Fatal("expected valid far stereo depth")
	}
	if dFar <= dNear+0.8 {
		t.Fatalf("expected far depth (%.3f) much larger than near depth (%.3f)", dFar, dNear)
	}

	flat := make([]byte, 384*192)
	if _, ok := estimateStereoDepthMeters(flat, 384, 192, 1); ok {
		t.Fatal("expected uniform dark frame to return ok=false")
	}
}

func TestSmoothDepthPoints(t *testing.T) {
	in := []DepthPoint{
		{T: 20000, D: 0.72},
		{T: 0, D: 0.70},
		{T: 10000, D: 3.50},
	}
	out := smoothDepthPoints(in)
	if len(out) != 3 || out[0].T != 0 || out[1].T != 10000 || out[2].T != 20000 {
		t.Fatalf("unexpected sort order: %+v", out)
	}
	if math.Abs(out[1].D-0.72) > 0.01 {
		t.Fatalf("median filter should remove spike, got %.3f", out[1].D)
	}
}
