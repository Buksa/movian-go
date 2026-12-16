package glw

import "testing"

// A container_z copies the constraints of its first visible child, so it must
// pick the copy again when that child is hidden or unhidden.
func TestContainerZConstraintsFollowChildHiddenState(t *testing.T) {
	gr := &glwRoot{}
	zc := glwContainerZClass
	gs := glwScopeCreate()
	z := glwCreate(gr, zc, nil, nil, nil, gs, nil, 0)
	a := glwCreate(gr, zc, z, nil, nil, gs, nil, 0)
	b := glwCreate(gr, zc, z, nil, nil, gs, nil, 0)
	glwSetConstraints(a, 0, 40, 0, glwConstraintY)
	glwSetConstraints(b, 24, 0, 0, glwConstraintX)

	if f := z.glwFlags & (glwConstraintX | glwConstraintY); f != glwConstraintY || glwReqHeight(z) != 40 {
		t.Fatalf("visible a: flags=%d height=%d, want Y 40", f, glwReqHeight(z))
	}

	glwHide(a)
	if f := z.glwFlags & (glwConstraintX | glwConstraintY); f != glwConstraintX || glwReqWidth(z) != 24 {
		t.Fatalf("a hidden: flags=%d width=%d, want X 24", f, glwReqWidth(z))
	}

	glwUnhide(a)
	if f := z.glwFlags & (glwConstraintX | glwConstraintY); f != glwConstraintY || glwReqHeight(z) != 40 {
		t.Fatalf("a unhidden: flags=%d height=%d, want Y 40", f, glwReqHeight(z))
	}
}
