package render

import (
	"math"

	"github.com/ronan-s1/cursor-minitoo/internal/protocol"
)

// Exact flat retro Clawd palette matching the iconic mascot.
var (
	clawdBody    = rgb{218, 119, 86}
	clawdErrBody = rgb{232, 78, 72}
	clawdEye     = rgb{12, 12, 14}
)

// Exact 12x8 Clawd silhouette (drawn at scale 6 => 72x48 px):
//   - Blocky rectangular body (cols 2..9, rows 0..5)
//   - Two crisp square eyes at col 3 and col 8, row 1
//   - Two chunky side arms (cols 0..1 and 10..11, rows 2..3)
//   - Four stubby legs with wider middle gap (cols 2, 4, 7, 9, rows 6..7)

var clawdBase = [8]string{
	"..OOOOOOOO..",
	"..OEOOOOEO..",
	"OOOOOOOOOOOO",
	"OOOOOOOOOOOO",
	"..OOOOOOOO..",
	"..OOOOOOOO..",
	"..O.O..O.O..",
	"..O.O..O.O..",
}

var clawdIdleBase = [8]string{
	"..OOOOOOOO..",
	"..OOOOOOOO..", // sleepy horizontal eyes drawn below
	"OOOOOOOOOOOO",
	"OOOOOOOOOOOO",
	"..OOOOOOOO..",
	"..OOOOOOOO..",
	"..O.O..O.O..",
	"..O.O..O.O..",
}

var clawdWorkStep = [8]string{
	"..OOOOOOOO..",
	"..OEOOOOEO..",
	"OOOOOOOOOOOO",
	"OOOOOOOOOOOO",
	"..OOOOOOOO..",
	"..OOOOOOOO..",
	"..O.O..O.O..",
	"..O......O..",
}

var clawdApproveRaised = [8]string{
	"..OOOOOOOO..",
	"OOOEOOOOEOOO",
	"OOOOOOOOOOOO",
	"..OOOOOOOO..",
	"..OOOOOOOO..",
	"..OOOOOOOO..",
	"..O.O..O.O..",
	"..O.O..O.O..",
}

func drawClawdScene(frame []byte, mode protocol.Mode, pal palette, frameIdx, frameCount int) {
	const scale = 6
	baseX := (Width - 12*scale) / 2 // 28
	baseY := 27

	phase := float64(frameIdx) / float64(frameCount)
	bob := int(math.Round(math.Sin(phase * math.Pi * 2)))

	switch mode {
	case protocol.ModeIdle:
		yOff := 0
		if frameIdx >= frameCount/2 {
			yOff = 1
		}
		drawClawdSprite(frame, baseX, baseY+yOff, scale, clawdIdleBase, clawdBody)
		// Sleepy horizontal eyes.
		eyeY := baseY + yOff + 1*scale + 2
		drawRect(frame, baseX+3*scale, eyeY, scale, 2, clawdEye)
		drawRect(frame, baseX+8*scale, eyeY, scale, 2, clawdEye)
		// Gentle floating Z in the upper-right.
		zShift := (frameIdx * 2) % 6
		drawText(frame, 106, 32-zShift, "Z", 1, pal.bright)

	case protocol.ModeWorking:
		yOff := -absInt(bob) * 2
		drawClawdSprite(frame, baseX, baseY+yOff, scale, clawdBase, clawdBody)

	case protocol.ModeApprove:
		sprite := clawdBase
		yOff := 0
		if frameIdx%2 == 1 {
			sprite = clawdApproveRaised
			yOff = -2
		}
		drawClawdSprite(frame, baseX-4, baseY+yOff, scale, sprite, clawdBody)
		// Steady '?' beside Clawd (no flashing).
		drawText(frame, 104, 28, "?", 2, pal.accent)

	case protocol.ModeDone:
		yOff := -absInt(bob) * 3
		drawClawdSprite(frame, baseX, baseY+yOff, scale, clawdBase, clawdBody)

	case protocol.ModeError:
		shake := -2
		if frameIdx%2 == 1 {
			shake = 2
		}
		drawClawdSprite(frame, baseX+shake, baseY, scale, clawdBase, clawdErrBody)
		// Steady '!' beside Clawd (no flashing).
		drawRect(frame, 107, 29, 4, 12, pal.accent)
		drawRect(frame, 107, 45, 4, 4, pal.accent)

	case protocol.ModeMeeting:
		sprite := clawdBase
		yOff := -absInt(bob) * 2
		if frameIdx%2 == 1 {
			sprite = clawdApproveRaised
		}
		drawClawdSprite(frame, baseX-4, baseY+yOff, scale, sprite, clawdBody)
		// Compact clock icon beside Clawd.
		drawRing(frame, 109, 39, 8, pal.accent, 2)
		drawRect(frame, 108, 34, 2, 6, pal.bright)
		drawRect(frame, 108, 38, 5, 2, pal.bright)
	}
}

func drawClawdSprite(frame []byte, x, y, scale int, sprite [8]string, body rgb) {
	for row := 0; row < len(sprite); row++ {
		for col := 0; col < len(sprite[row]); col++ {
			var c rgb
			switch sprite[row][col] {
			case 'O':
				c = body
			case 'E':
				c = clawdEye
			default:
				continue
			}
			drawRect(frame, x+col*scale, y+row*scale, scale, scale, c)
		}
	}
}

func absInt(n int) int {
	if n < 0 {
		return -n
	}
	return n
}
