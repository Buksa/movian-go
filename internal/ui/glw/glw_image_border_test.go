package glw

import "testing"

// monotone: a quad between rows i and i+1 has a non-negative extent exactly
// when this holds, whichever way round the axis runs.
func borderMonotone(v [4]float32) bool {
	span := v[3] - v[0]
	return (v[1]-v[0])*span >= 0 && (v[2]-v[1])*span >= 0 && (v[3]-v[2])*span >= 0
}

// C: tests/tooling/glw/test_image_border.c (Buksa/movian)
func TestGlwImageBorderAxisMonotone(t *testing.T) {
	borders := []int16{0, 1, 3, 4, 8, 12, 24}
	extents := []float32{8, 24, 37, 74, 300}
	for _, dir := range []struct {
		name       string
		start, end float32
	}{{"x", -1, 1}, {"y", 1, -1}} {
		for _, b := range borders {
			for _, e := range extents {
				var v [4]float32
				glwImageBorderAxis(&v, dir.start, b, b, dir.end, e)
				if !borderMonotone(v) || v[0] != dir.start || v[3] != dir.end {
					t.Errorf("%s border=%d extent=%v -> %v", dir.name, b, e, v)
				}
			}
		}
	}
	for _, c := range [][2]int16{{2, 10}, {10, 2}} {
		var v [4]float32
		glwImageBorderAxis(&v, -1, c[0], c[1], 1, 40)
		if !borderMonotone(v) {
			t.Errorf("asymmetric %v -> %v", c, v)
		}
	}
}

func TestGlwImageBorderAxisEdges(t *testing.T) {
	var v [4]float32
	glwImageBorderAxis(&v, -1, 4, 0, 1, 40)
	if !(v[1] > -1 && v[2] == 1) {
		t.Errorf("low border must move row 1 only: %v", v)
	}
	glwImageBorderAxis(&v, -1, 0, 4, 1, 40)
	if !(v[1] == -1 && v[2] < 1) {
		t.Errorf("high border must move row 2 only: %v", v)
	}
}

func TestGlwImageBorderAxisClampsToCentre(t *testing.T) {
	for _, dir := range [][2]float32{{-1, 1}, {1, -1}} {
		var v [4]float32
		glwImageBorderAxis(&v, dir[0], 40, 40, dir[1], 10)
		if !borderMonotone(v) || v[1] != 0 || v[2] != 0 {
			t.Errorf("dir %v: %v", dir, v)
		}
	}
}

// y runs +1 -> -1: the top border (texture t=0) must land at the +1 end.
// Asymmetric on purpose: equal borders pass even with the two swapped.
func TestGlwImageBorderAxisYTopBorderAtTop(t *testing.T) {
	var v [4]float32
	glwImageBorderAxis(&v, 1, 8, 2, -1, 40)
	if v[0] != 1 || v[3] != -1 || !borderMonotone(v) || !((1 - v[1]) > (v[2] - (-1))) {
		t.Errorf("top=8 bottom=2 -> %v", v)
	}
}

// The real layout: the y rows of the tesselated mesh must descend.
func TestGlwImageLayoutTesselatedYRowsDescend(t *testing.T) {
	gi := &GlwImage{}
	gi.giBorder = [4]int16{3, 8, 3, 2}
	glt := &GlwLoadableTexture{}
	glt.gltS, glt.gltT, glt.gltXs, glt.gltYs = 1, 1, 16, 16
	rc := &glwRctx{rcWidth: 100, rcHeight: 50}
	glwRendererSetup(&gi.giGr, 16, 18, borderobject)
	glwImageLayoutTesselated(nil, rc, gi, glt)
	// vertex index = y*4 + x; read back the y of column 0 for each row.
	var ys [4]float32
	for r := range 4 {
		ys[r] = gi.giGr.grVertices[r*4*vertexSize+1]
	}
	// Asymmetric on purpose: the top inset must be the bigger one, so a
	// top/bottom swap at the call site fails.
	if !borderMonotone(ys) || ys[0] != 1 || ys[3] != -1 || !(1-ys[1] > ys[2]+1) {
		t.Errorf("rows %v", ys)
	}
}

// alphaEdges uses the same axis helper; it once indexed vex[x][0] on the
// old [4][2] layout.
func TestGlwImageLayoutAlphaEdgesYRowsDescend(t *testing.T) {
	gi := &GlwImage{}
	gi.giAlphaEdge = 4
	glt := &GlwLoadableTexture{}
	glt.gltS, glt.gltT, glt.gltXs, glt.gltYs = 1, 1, 16, 16
	rc := &glwRctx{rcWidth: 100, rcHeight: 50}
	glwRendererSetup(&gi.giGr, 16, 18, borderobject)
	glwImageLayoutAlphaEdges(&glwRoot{}, rc, gi, glt)
	var ys, xs [4]float32
	for r := range 4 {
		ys[r] = gi.giGr.grVertices[r*4*vertexSize+1]
		xs[r] = gi.giGr.grVertices[r*vertexSize]
	}
	if !borderMonotone(ys) || ys[0] != 1 || ys[3] != -1 || !borderMonotone(xs) {
		t.Errorf("rows %v cols %v", ys, xs)
	}
}
