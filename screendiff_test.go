package main

import (
	"image"
	"image/color"
	"image/draw"
	"testing"
)

func screen(w, h int) *image.RGBA {
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	draw.Draw(img, img.Bounds(), image.NewUniform(color.RGBA{A: 255}), image.Point{}, draw.Src)
	return img
}

func fill(img *image.RGBA, r image.Rectangle, c color.RGBA) *image.RGBA {
	out := image.NewRGBA(img.Bounds())
	copy(out.Pix, img.Pix)
	draw.Draw(out, r, image.NewUniform(c), image.Point{}, draw.Src)
	return out
}

func TestDialogAppearedInTheRunCorner(t *testing.T) {
	before := screen(1280, 800)
	area := runDialogArea(1280, 800)
	withRun := fill(before, image.Rect(8, 512, 435, 748), color.RGBA{240, 240, 240, 255})
	if !diffScreens(before, withRun, area).dialogAppeared() {
		t.Fatal("a Run dialog painting the corner was not recognised")
	}
	titleOnly := fill(before, image.Rect(8, 512, 435, 540), color.RGBA{0, 90, 200, 255})
	if diffScreens(before, titleOnly, area).dialogAppeared() {
		t.Fatal("a title-bar repaint of an existing dialog counted as a new dialog")
	}
	elsewhere := fill(withRun, image.Rect(600, 100, 1200, 500), color.RGBA{255, 255, 255, 255})
	if diffScreens(before, elsewhere, area).dialogAppeared() {
		t.Fatal("a large change outside the corner was accepted")
	}
}

func TestDialogToggledWhateverRepaintsElsewhere(t *testing.T) {
	desktop := screen(1280, 800)
	area := runDialogArea(1280, 800)
	withRun := fill(desktop, image.Rect(8, 512, 435, 748), color.RGBA{240, 240, 240, 255})
	withConsole := fill(desktop, image.Rect(500, 50, 1200, 450), color.RGBA{12, 12, 12, 255})
	if !diffScreens(withRun, desktop, area).dialogToggled() {
		t.Error("a Run dialog that closed was not recognised")
	}
	if !diffScreens(withRun, withConsole, area).dialogToggled() {
		t.Error("a Run dialog that closed as a console opened was not recognised")
	}
	if diffScreens(withRun, withRun, area).dialogToggled() {
		t.Error("a Run dialog that stayed open counted as closed")
	}
}

func TestPasteLandedInsideTheDialog(t *testing.T) {
	area := runDialogArea(1280, 800)
	base := fill(screen(1280, 800), image.Rect(8, 512, 435, 748), color.RGBA{240, 240, 240, 255})
	typed := fill(base, image.Rect(85, 615, 380, 630), color.RGBA{0, 0, 0, 255})
	inNotepad := fill(base, image.Rect(48, 120, 700, 170), color.RGBA{0, 0, 0, 255})
	for _, tc := range []struct {
		name   string
		change screenChange
		landed bool
	}{
		{"text in the Run box", diffScreens(base, typed, area), true},
		{"text in the Run box while another window repaints", diffScreens(base, fill(typed, image.Rect(600, 100, 1200, 500), color.RGBA{255, 255, 255, 255}), area), true},
		{"issue 37: Run box text with more change elsewhere", screenChange{inside: 4952, outside: 6361, area: 163200}, true},
		{"text in another window", diffScreens(base, inNotepad, area), false},
		{"text in another window while the Run caret blinks", diffScreens(base, fill(inNotepad, image.Rect(85, 615, 87, 631), color.RGBA{0, 0, 0, 255}), area), false},
		{"text in another window while an icon in the corner repaints", diffScreens(base, fill(inNotepad, image.Rect(12, 760, 36, 784), color.RGBA{0, 120, 215, 255}), area), false},
		{"no change", diffScreens(base, base, area), false},
	} {
		if got := tc.change.landedInside(); got != tc.landed {
			t.Errorf("%s [%s]: landedInside = %v, want %v", tc.name, tc.change, got, tc.landed)
		}
	}
}
