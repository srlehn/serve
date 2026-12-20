package jabstream

import (
	"image"
	"testing"
)

// Every length from the smallest symbol to three of the largest is
// filled but for fewer than 4 modules, with the primary the largest
// where the version limit leaves a choice.
func TestDivideFillsTheLength(t *testing.T) {
	for length := side(minVersion); length <= 3*side(maxVersion); length++ {
		outer, inner := divide(length)
		filled := side(inner)
		if outer != 0 {
			filled += 2 * side(outer)
		}
		if outer > inner && outer < maxVersion || inner > maxVersion {
			t.Errorf("length %d: versions %d, %d, %d", length, outer, inner, outer)
		}
		single := length < 3*side(minVersion)
		if free := length - filled; (outer == 0) != single || free < 0 || free > 3 {
			t.Errorf("length %d: versions %d, %d, %d leave %d modules free", length, outer, inner, outer, free)
		}
	}
	if outer, inner := divide(10000); outer != maxVersion || inner != maxVersion {
		t.Errorf("an endless length got versions %d and %d", outer, inner)
	}
}

func TestAreaPlan(t *testing.T) {
	for _, tt := range []struct {
		area    image.Point
		symbols int
		modules image.Point
	}{
		{image.Pt(239, 135), 9, image.Pt(239, 135)},
		{image.Pt(138, 242), 9, image.Pt(135, 239)},
		{image.Pt(90, 40), 3, image.Pt(87, 37)},
		{image.Pt(40, 90), 3, image.Pt(37, 87)},
		{image.Pt(50, 50), 1, image.Pt(49, 49)},
	} {
		plan, err := Plan{Area: tt.area}.withDefaults().opaquePlan(1)
		if err != nil {
			t.Errorf("area %v: %v", tt.area, err)
			continue
		}
		if got := len(plan.SymbolCapacities()); got != tt.symbols {
			t.Errorf("area %v has %d symbols, want %d", tt.area, got, tt.symbols)
		}
		if got := plan.ModuleDimensions(); got != tt.modules {
			t.Errorf("area %v fills %v, want %v", tt.area, got, tt.modules)
		}
	}
	for _, area := range []image.Point{{20, 100}, {100, 20}, {-1, -1}, {0, 100}} {
		if _, err := (Plan{Area: area}).withDefaults().opaquePlan(1); err == nil {
			t.Errorf("area %v was accepted", area)
		}
	}
}
