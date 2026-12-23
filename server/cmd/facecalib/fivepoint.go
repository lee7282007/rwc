package main

import "math"

// Five-point diagnostics: is a face's stored five-point set the helper's
// ArcFace template or its mirror image, and how far is it from the template?
// A mirrored set is the bug Gate A found (the eyes ordered by image x on a
// face turned past about 90°): no rotation fits it, so the aligned crop and
// its embedding are garbage.

// arcface is the 112×112 ArcFace template the helper aligns to (eye, eye,
// nose, mouth corner, mouth corner; top-left origin), as in
// cmd/rwc-vision/faces.swift.
var arcface = [5][2]float64{{38.2946, 51.6963}, {73.5318, 51.5014}, {56.0252, 71.7366}, {41.5493, 92.3655}, {70.7299, 92.2041}}

// maxFitResidual is the fit residual (template px) above which a five-point
// set counts as far from the template: proper faces sit near 3 px, mirrored
// sets near 20 px.
const maxFitResidual = 10

// mirroredFive reports whether five stored points (eye, eye, nose, mouth
// corner, mouth corner; top-left origin, y down) are the template's mirror
// image: the mouth lies counter-clockwise of e1→e2, cross(e2 − e1, mouth
// midpoint − eye midpoint) < 0, so only a reflection maps them onto the
// template. A rotation keeps the sign, and so does scaling x and y by a
// preview's width and height, so normalized points answer it. ok is false
// without five points.
func mirroredFive(lm [][2]float64) (mirrored, ok bool) {
	if len(lm) != 5 {
		return false, false
	}
	e1, e2, m1, m2 := lm[0], lm[1], lm[3], lm[4]
	ux, uy := e2[0]-e1[0], e2[1]-e1[1]
	vx, vy := (m1[0]+m2[0]-e1[0]-e2[0])/2, (m1[1]+m2[1]-e1[1]-e2[1])/2
	return ux*vy-uy*vx < 0, true
}

// fiveResidual is the mean distance, in template pixels, between the
// template and five stored points (normalized; scaled back to the w×h
// preview first) after the least-squares similarity fit without reflection,
// the fit the helper's warp uses. ok is false without five points, a
// preview size or any spread between the points.
func fiveResidual(lm [][2]float64, w, h int) (float64, bool) {
	if len(lm) != 5 || w <= 0 || h <= 0 {
		return 0, false
	}
	var src [5][2]float64
	var msx, msy, mdx, mdy float64
	for i, p := range lm {
		src[i] = [2]float64{p[0] * float64(w), p[1] * float64(h)}
		msx, msy = msx+src[i][0]/5, msy+src[i][1]/5
		mdx, mdy = mdx+arcface[i][0]/5, mdy+arcface[i][1]/5
	}
	var num1, num2, den float64
	for i := range src {
		px, py := src[i][0]-msx, src[i][1]-msy
		qx, qy := arcface[i][0]-mdx, arcface[i][1]-mdy
		num1 += px*qx + py*qy
		num2 += px*qy - py*qx
		den += px*px + py*py
	}
	if !(den > 1e-12) {
		return 0, false
	}
	a, b := num1/den, num2/den
	var sum float64
	for i := range src {
		px, py := src[i][0]-msx, src[i][1]-msy
		sum += math.Hypot(a*px-b*py+mdx-arcface[i][0], b*px+a*py+mdy-arcface[i][1])
	}
	return sum / 5, true
}
