package render

import (
	"math"

	"github.com/ronan-s1/cursor-minitoo/internal/protocol"
)

// drawModelMascot draws the mascot/logo matching snap.Model (Clawd for Claude/default,
// Gemini sparkle for Gemini, Grok slashed ring for Grok, OpenAI bloom for GPT,
// isometric cube for Cursor/Composer).
func drawModelMascot(frame []byte, snap protocol.DisplaySnapshot, mode protocol.Mode, pal palette, frameIdx, frameCount int) {
	if mode == protocol.ModeIdle {
		drawSleepingMascot(frame, snap, pal, frameIdx, frameCount)
		return
	}
	if mode == protocol.ModeMeeting {
		drawClawdScene(frame, mode, pal, frameIdx, frameCount)
		return
	}

	switch protocol.ModelFamily(snap.Model) {
	case "gemini":
		drawGeminiLogo(frame, mode, pal, frameIdx, frameCount)
	case "grok":
		drawGrokLogo(frame, mode, pal, frameIdx, frameCount)
	case "gpt":
		drawGPTLogo(frame, mode, pal, frameIdx, frameCount)
	case "muse":
		drawMuseLogo(frame, mode, pal, frameIdx, frameCount)
	case "kimi":
		drawKimiLogo(frame, mode, pal, frameIdx, frameCount)
	case "glm":
		drawGLMLogo(frame, mode, pal, frameIdx, frameCount)
	case "cursor":
		drawCursorLogo(frame, mode, pal, frameIdx, frameCount)
	default:
		drawClawdScene(frame, mode, pal, frameIdx, frameCount)
	}
}

func mascotMotion(mode protocol.Mode, frameIdx, frameCount int) (dx, dy int) {
	phase := float64(frameIdx) / float64(frameCount)
	bob := int(math.Round(math.Sin(phase * math.Pi * 2)))
	switch mode {
	case protocol.ModeWorking:
		return 0, -absInt(bob) * 2
	case protocol.ModeDone:
		return 0, -absInt(bob) * 3
	case protocol.ModeError:
		if frameIdx%2 == 1 {
			return 2, 0
		}
		return -2, 0
	case protocol.ModeApprove:
		if frameIdx%2 == 1 {
			return -4, -2
		}
		return -4, 0
	default:
		return 0, 0
	}
}

func drawModeAdornment(frame []byte, mode protocol.Mode, pal palette) {
	switch mode {
	case protocol.ModeApprove:
		drawText(frame, 104, 28, "?", 2, pal.accent)
	case protocol.ModeError:
		drawRect(frame, 107, 29, 4, 12, pal.accent)
		drawRect(frame, 107, 45, 4, 4, pal.accent)
	}
}

// drawGeminiLogo renders the iconic 4-pointed Gemini sparkle with blue-violet-cyan gradient.
func drawGeminiLogo(frame []byte, mode protocol.Mode, pal palette, frameIdx, frameCount int) {
	dx, dy := mascotMotion(mode, frameIdx, frameCount)
	cx, cy := 64+dx, 52+dy

	phase := float64(frameIdx) / float64(frameCount)
	pulse := (math.Sin(phase*math.Pi*2) + 1) / 2
	radius := 21.0
	if mode == protocol.ModeWorking {
		radius = 19.5 + pulse*2.5
	}

	drawFourPointStar(frame, cx, cy, radius, 0.58, func(x, y int) rgb {
		if mode == protocol.ModeError {
			return rgb{245, 88, 96}
		}
		// Smooth diagonal gradient: Google blue -> violet -> bright cyan.
		t := clamp01(float64((x-cx)+(y-cy))/(radius*2.0) + 0.5)
		if t < 0.5 {
			return lerpRGB(rgb{66, 133, 244}, rgb{155, 114, 203}, t*2)
		}
		return lerpRGB(rgb{155, 114, 203}, rgb{110, 224, 255}, (t-0.5)*2)
	})

	// Twinkling mini-sparkle in upper-right.
	sparkR := 5.0 + pulse*3.0
	drawFourPointStar(frame, cx+21, cy-16, sparkR, 0.55, func(_, _ int) rgb {
		if mode == protocol.ModeError {
			return pal.bright
		}
		return rgb{175, 232, 255}
	})

	drawModeAdornment(frame, mode, pal)
}

func drawFourPointStar(frame []byte, cx, cy int, r, exp float64, colorAt func(x, y int) rgb) {
	bound := int(math.Ceil(r))
	limit := math.Pow(r, exp)
	for y := cy - bound; y <= cy+bound; y++ {
		ay := math.Abs(float64(y - cy))
		for x := cx - bound; x <= cx+bound; x++ {
			ax := math.Abs(float64(x - cx))
			if math.Pow(ax, exp)+math.Pow(ay, exp) <= limit {
				setPixel(frame, x, y, colorAt(x, y))
			}
		}
	}
}

// drawGrokLogo renders the iconic Grok slashed-orbit ring.
func drawGrokLogo(frame []byte, mode protocol.Mode, pal palette, frameIdx, frameCount int) {
	dx, dy := mascotMotion(mode, frameIdx, frameCount)
	cx, cy := 64+dx, 52+dy

	mainColor := rgb{240, 244, 255}
	slashColor := rgb{148, 226, 255}
	if mode == protocol.ModeError {
		mainColor = rgb{255, 96, 96}
		slashColor = rgb{255, 200, 190}
	}

	// Outer ring with crisp gap along the slash cut.
	const outerR = 19.0
	const innerR = 13.5
	for y := cy - 24; y <= cy+24; y++ {
		fy := float64(y - cy)
		for x := cx - 24; x <= cx+24; x++ {
			fx := float64(x - cx)
			dist := math.Hypot(fx, fy)
			// Diagonal slash line: fx + fy == 0 (bottom-left to top-right).
			slashDist := math.Abs(fx+fy) / math.Sqrt2
			if dist >= innerR && dist <= outerR {
				// Leave a small dark gap around the slash so it reads as cutting through the ring.
				if slashDist > 4.2 || slashDist < 2.2 {
					setPixel(frame, x, y, mainColor)
				}
			}
		}
	}

	// Bold diagonal slash extending past the ring.
	phase := float64(frameIdx) / float64(frameCount)
	ext := 23.0
	if mode == protocol.ModeWorking {
		ext = 22.0 + math.Sin(phase*math.Pi*2)*2.0
	}
	for y := cy - 25; y <= cy+25; y++ {
		fy := float64(y - cy)
		for x := cx - 25; x <= cx+25; x++ {
			fx := float64(x - cx)
			along := (fx - fy) / math.Sqrt2
			perp := math.Abs(fx+fy) / math.Sqrt2
			if math.Abs(along) <= ext && perp <= 2.3 {
				setPixel(frame, x, y, slashColor)
			}
		}
	}

	drawModeAdornment(frame, mode, pal)
}

// drawGPTLogo renders an accurate 6-loop interlocked OpenAI knot (6 rounded lobes
// whose straight inner tangent edges form a clean central hexagon).
func drawGPTLogo(frame []byte, mode protocol.Mode, pal palette, frameIdx, frameCount int) {
	dx, dy := mascotMotion(mode, frameIdx, frameCount)
	cx, cy := 64+dx, 52+dy

	stroke := rgb{242, 246, 250}
	if mode == protocol.ModeError {
		stroke = rgb{255, 102, 104}
	}

	baseAngle := -math.Pi / 2.0
	if mode == protocol.ModeWorking {
		baseAngle += (float64(frameIdx) / float64(frameCount)) * (math.Pi / 3.0)
	}

	// Exact OpenAI blossom geometry:
	// Inner regular hexagon has apothem `a` (distance from center to each flat side).
	// Each of the 6 loops sits on one side of the hexagon:
	// - A straight segment extending outward along the hexagon edge direction from the
	//   hexagon corner to the arc tangent point.
	// - A circular arc of radius `r` (spanning ~200 deg) curving around the outside
	//   and meeting the adjacent loop cleanly.
	const (
		a     = 7.0  // inner hexagon apothem
		r     = 9.0  // outer lobe radius
		thick = 1.65 // stroke half-width
	)
	// Hex side length s = 2 * a / sqrt(3) ≈ 8.08
	// Arc center in local (u radial, v tangential) coords:
	// The tangent line to the hexagon is at u = a, and the inner leg runs along v = -a/sqrt(3)
	// Let's place each lobe's arc center at (u0, v0) = (a + r*0.5, r*0.5) so:
	//   - Bottom of arc (u = u0 - r) is close to center, and straight leg along v = v0 - r
	//     forms the exact side of the inner hexagon!
	// Even cleaner: in local coords where +v is along the hexagon edge direction and +u is outward normal:
	//   Hexagon edge line is u = a (actually each edge has normal at angle k*60°).
	//   The straight edge runs from v = -a/sqrt(3) to v = +a/sqrt(3) + r*0.866.
	//   At v_end, a circular arc of radius r centered at (u_c, v_c) connects smoothly!
	//   Specifically, for exact 6-fold OpenAI knot:
	//   Center of circle k is at polar distance D = 10.6, angle = baseAngle + k*60° + 30°.
	//   Arc spans from the inner tangent point to the outer intersection with circle (k+1).
	const D = 10.8
	const arcR = 9.4

	for k := 0; k < 6; k++ {
		ang := baseAngle + float64(k)*(math.Pi/3.0)
		cosA, sinA := math.Cos(ang), math.Sin(ang)

		// Local frame for lobe k:
		// +u = outward along ang, +v = perpendicular (ang + 90°).
		// Arc center at (u=D, v=0).
		// Straight leg tangent to the bottom of the arc at v = -arcR? No, tangent to the
		// left side of the arc (v = -arcR?): wait, the line u = 0..D at v = -arcR has distance arcR from center!
		// Wait: at v = -arcR, distance from origin is arcR, which is too large for inner hex.
		// To make inner hex apothem = 6.2, shift arc center to (u=D, v=+3.2):
		// Then the straight tangent line at v = 3.2 - arcR = -6.2 has exact distance 6.2 from origin!
		const uC = D
		const vC = 3.2
		const legV = vC - arcR // -6.2 => exact inner hexagon apothem!
		// The straight leg runs from u = -3.6 (the hexagon vertex) to u = uC (where it meets the arc smoothly!).
		// And the circular arc starts at (uC, legV) [angle -90° in (du, dv)] and sweeps
		// counter-clockwise by 210° (to +120° in (du, dv), where it meets lobe k+1's straight leg!).
		for py := cy - 25; py <= cy+25; py++ {
			fy := float64(py - cy)
			for px := cx - 25; px <= cx+25; px++ {
				fx := float64(px - cx)
				u := fx*cosA + fy*sinA
				v := -fx*sinA + fy*cosA

				onStroke := false
				// 1. Straight inner hexagon leg: v == legV, u in [-3.6, uC].
				if u >= -3.6 && u <= uC && math.Abs(v-legV) <= thick {
					onStroke = true
				}
				// 2. Outer circular lobe arc centered at (uC, vC), radius arcR,
				//    sweeping from -90° (bottom tangent) through 0° (+u outer tip) to +122°.
				du := u - uC
				dv := v - vC
				dist := math.Hypot(du, dv)
				if math.Abs(dist-arcR) <= thick {
					theta := math.Atan2(dv, du) // in [-pi, pi]
					if theta >= -math.Pi/2.0 && theta <= 2.13 {
						onStroke = true
					}
				}
				if onStroke {
					setPixel(frame, px, py, stroke)
				}
			}
		}
	}

	drawModeAdornment(frame, mode, pal)
}

// drawMuseLogo renders the Muse electric-blue cursive M brush-stroke logo.
func drawMuseLogo(frame []byte, mode protocol.Mode, pal palette, frameIdx, frameCount int) {
	dx, dy := mascotMotion(mode, frameIdx, frameCount)
	cx, cy := 64+dx, 52+dy

	// Polyline control points matching the Muse cursive "M" (3 peaks stepping slightly down left-to-right).
	pts := [][2]float64{
		{-26, 0},
		{-15, -16},
		{-18, 14},
		{-1, -12},
		{-3, 14},
		{14, -7},
		{12, 14},
		{25, 2},
	}

	const radius = 3.2
	for i := 0; i < len(pts)-1; i++ {
		ax, ay := pts[i][0], pts[i][1]
		bx, by := pts[i+1][0], pts[i+1][1]
		drawThickSegment(frame, cx, cy, ax, ay, bx, by, radius, func(x, y int) rgb {
			if mode == protocol.ModeError {
				return rgb{255, 86, 92}
			}
			t := clamp01(float64(x-(cx-26)) / 52.0)
			return lerpRGB(rgb{0, 82, 255}, rgb{0, 140, 255}, t)
		})
	}

	drawModeAdornment(frame, mode, pal)
}

// drawGLMLogo renders the GLM / Zhipu rounded square badge with its split geometric white Z.
func drawGLMLogo(frame []byte, mode protocol.Mode, pal palette, frameIdx, frameCount int) {
	dx, dy := mascotMotion(mode, frameIdx, frameCount)
	cx, cy := 64+dx, 52+dy

	bgFill := rgb{50, 50, 52}
	borderCol := rgb{242, 244, 248}
	zCol := rgb{248, 250, 255}
	if mode == protocol.ModeError {
		bgFill = rgb{64, 20, 24}
		borderCol = rgb{255, 92, 96}
		zCol = rgb{255, 224, 220}
	}

	// Rounded square container (42x42, corner radius 8).
	drawRoundedRect(frame, cx-21, cy-21, 42, 42, 8, bgFill, borderCol, 2)

	// Bold geometric Z inside [-13..13, -12..12]:
	// 1. Thick diagonal from top-right (13,-12) down to bottom-left (-13,12), width ~9.
	// 2. Top-left bar from (-13,-12) to (0,-12) height 5, separated by a crisp diagonal gap.
	// 3. Bottom-right bar from (0,12) to (13,12) height 5, separated by a crisp diagonal gap.
	for y := cy - 12; y <= cy+12; y++ {
		fy := float64(y - cy)
		for x := cx - 13; x <= cx+13; x++ {
			fx := float64(x - cx)
			// Centerline of main diagonal: fx = -0.68 * fy (tilted /).
			diagX := -0.68 * fy
			inMainDiag := fx >= diagX-4.6 && fx <= diagX+4.6
			// Top-left bar: y in [-12..-7], to the left of diagonal with a 2.4px gap.
			inTopLeft := fy <= -7.0 && fx <= diagX-7.0
			// Bottom-right bar: y in [7..12], to the right of diagonal with a 2.4px gap.
			inBotRight := fy >= 7.0 && fx >= diagX+7.0

			if inMainDiag || inTopLeft || inBotRight {
				setPixel(frame, x, y, zCol)
			}
		}
	}

	drawModeAdornment(frame, mode, pal)
}

// drawKimiLogo renders the Kimi bold white K with its signature blue upper-right droplet.
func drawKimiLogo(frame []byte, mode protocol.Mode, pal palette, frameIdx, frameCount int) {
	dx, dy := mascotMotion(mode, frameIdx, frameCount)
	cx, cy := 64+dx, 52+dy

	kCol := rgb{248, 250, 255}
	dotCol := rgb{24, 138, 255}
	if mode == protocol.ModeError {
		kCol = rgb{255, 224, 220}
		dotCol = rgb{255, 86, 92}
	}

	// Vertical stem of K.
	drawRect(frame, cx-16, cy-14, 6, 32, kCol)

	// Upper diagonal arm from stem (-10, 2) up-right to (8, -14).
	drawThickSegment(frame, cx, cy, -10, 2, 7, -12, 3.0, func(_, _ int) rgb { return kCol })

	// Lower diagonal leg from (-4, 0) down-right to (11, 15) with subtle flare.
	drawThickSegment(frame, cx, cy, -4, 0, 10, 14, 3.1, func(_, _ int) rgb { return kCol })
	drawRect(frame, cx+8, cy+13, 5, 4, kCol)

	// Signature blue droplet in upper-right (pulsing slightly when working).
	phase := float64(frameIdx) / float64(frameCount)
	dropR := 4.5
	if mode == protocol.ModeWorking {
		dropR = 4.2 + ((math.Sin(phase*math.Pi*2)+1)/2)*1.0
	}
	dropX, dropY := cx+17, cy-17
	drawCircle(frame, dropX, dropY, int(math.Round(dropR)), dotCol)
	// Pointed bottom-left corner of the Kimi droplet.
	drawRect(frame, dropX-int(math.Round(dropR)), dropY, int(math.Round(dropR)), int(math.Round(dropR)), dotCol)

	drawModeAdornment(frame, mode, pal)
}

func drawThickSegment(frame []byte, cx, cy int, ax, ay, bx, by, r float64, colorAt func(x, y int) rgb) {
	minX := int(math.Floor(math.Min(ax, bx)-r)) - 1
	maxX := int(math.Ceil(math.Max(ax, bx)+r)) + 1
	minY := int(math.Floor(math.Min(ay, by)-r)) - 1
	maxY := int(math.Ceil(math.Max(ay, by)+r)) + 1

	vx, vy := bx-ax, by-ay
	lenSq := vx*vx + vy*vy
	rSq := r * r

	for y := minY; y <= maxY; y++ {
		fy := float64(y)
		for x := minX; x <= maxX; x++ {
			fx := float64(x)
			t := 0.0
			if lenSq > 0 {
				t = clamp01(((fx-ax)*vx + (fy-ay)*vy) / lenSq)
			}
			px, py := ax+t*vx, ay+t*vy
			dx, dy := fx-px, fy-py
			if dx*dx+dy*dy <= rSq {
				setPixel(frame, cx+x, cy+y, colorAt(cx+x, cy+y))
			}
		}
	}
}

func drawRoundedRect(frame []byte, x, y, w, h, r int, fill, border rgb, borderW int) {
	for yy := y; yy < y+h; yy++ {
		for xx := x; xx < x+w; xx++ {
			// Distance from inner corner centers.
			var dx, dy float64
			if xx < x+r {
				dx = float64((x + r) - xx)
			} else if xx >= x+w-r {
				dx = float64(xx - (x + w - r - 1))
			}
			if yy < y+r {
				dy = float64((y + r) - yy)
			} else if yy >= y+h-r {
				dy = float64(yy - (y + h - r - 1))
			}
			dist := math.Hypot(dx, dy)
			if dist > float64(r) {
				continue
			}
			isBorder := dist >= float64(r-borderW) ||
				xx < x+borderW || xx >= x+w-borderW ||
				yy < y+borderW || yy >= y+h-borderW
			if isBorder {
				setPixel(frame, xx, yy, border)
			} else {
				setPixel(frame, xx, yy, fill)
			}
		}
	}
}

// drawCursorLogo renders a crisp 3D isometric Cursor cube.
func drawCursorLogo(frame []byte, mode protocol.Mode, pal palette, frameIdx, frameCount int) {
	dx, dy := mascotMotion(mode, frameIdx, frameCount)
	cx, cy := 64+dx, 52+dy

	topColor := rgb{240, 246, 255}
	leftColor := rgb{140, 165, 200}
	rightColor := rgb{72, 92, 128}
	if mode == protocol.ModeError {
		topColor = rgb{255, 210, 205}
		leftColor = rgb{235, 92, 96}
		rightColor = rgb{150, 42, 48}
	}

	// Isometric hexagon of radius R=21 split into 3 diamond faces.
	const R = 21.0
	for y := cy - 22; y <= cy+22; y++ {
		fy := float64(y - cy)
		for x := cx - 22; x <= cx+22; x++ {
			fx := float64(x - cx)
			ax := math.Abs(fx)
			if ax > R*0.866 {
				continue
			}
			// Hexagon bounds: |y| <= R - |x|/sqrt(3)
			if math.Abs(fy) > R-ax/1.732 {
				continue
			}
			// Top diamond: fy < -ax/1.732 ? No, center is (0,0), top face is fy <= -|fx|/sqrt(3) + 0?
			// Standard isometric cube centered at (0,0):
			// Top face: fy <= 0 and fy <= -0.577*|fx|? No: vertices are (0,-R), (w,-R/2), (0,0), (-w,-R/2)
			// Line from (0,0) to (w,-R/2) is fy = -fx / sqrt(3)
			if fy <= -ax/1.732 {
				setPixel(frame, x, y, topColor)
			} else if fx < 0 {
				setPixel(frame, x, y, leftColor)
			} else {
				setPixel(frame, x, y, rightColor)
			}
		}
	}

	drawModeAdornment(frame, mode, pal)
}

func clamp01(v float64) float64 {
	if v < 0 {
		return 0
	}
	if v > 1 {
		return 1
	}
	return v
}

func lerpRGB(a, b rgb, t float64) rgb {
	return rgb{
		byte(math.Round(float64(a[0])*(1-t) + float64(b[0])*t)),
		byte(math.Round(float64(a[1])*(1-t) + float64(b[1])*t)),
		byte(math.Round(float64(a[2])*(1-t) + float64(b[2])*t)),
	}
}

// drawSleepingMascot draws the last-used model's logo shrunk to half size, tucked
// into a little bed with floating Zs. Falls back to the Cursor cube when no model is known.
func drawSleepingMascot(frame []byte, snap protocol.DisplaySnapshot, pal palette, frameIdx, frameCount int) {
	wood := rgb{110, 78, 56}
	sheet := rgb{204, 210, 228}
	pillow := rgb{238, 240, 250}
	blanket := rgb{70, 96, 170}
	blanketHi := rgb{110, 140, 214}

	// Bed frame: headboard, footboard, legs, mattress.
	drawRect(frame, 17, 40, 5, 32, wood)
	drawRect(frame, 106, 50, 5, 22, wood)
	drawRect(frame, 22, 58, 84, 9, sheet)
	drawRect(frame, 22, 67, 84, 2, wood)

	// Pillow.
	drawRect(frame, 26, 53, 26, 6, pillow)

	// Sleeper, breathing gently (1px bob on half the frames).
	bob := 0
	if frameIdx >= frameCount/2 {
		bob = 1
	}

	fam := protocol.ModelFamily(snap.Model)
	if fam == "claude" {
		// Draw Clawd natively at scale 2 (24x16) so arms, eyes, and legs stay crisp
		// and exact without resampling dilation.
		const scale = 2
		const baseX, baseY = 30, 37
		drawClawdSprite(frame, baseX, baseY+bob, scale, clawdIdleBed, clawdBody)
		eyeY := baseY + bob + 1*scale + 1
		drawRect(frame, baseX+3*scale, eyeY, scale, 1, clawdEye)
		drawRect(frame, baseX+8*scale, eyeY, scale, 1, clawdEye)
	} else {
		// Render the logo full size into a scratch frame, then scale its tight
		// non-empty bounding box uniformly onto the pillow.
		scratch := make([]byte, len(frame))
		switch fam {
		case "gemini":
			drawGeminiLogo(scratch, protocol.ModeIdle, pal, 0, frameCount)
		case "grok":
			drawGrokLogo(scratch, protocol.ModeIdle, pal, 0, frameCount)
		case "gpt":
			drawGPTLogo(scratch, protocol.ModeIdle, pal, 0, frameCount)
		case "muse":
			drawMuseLogo(scratch, protocol.ModeIdle, pal, 0, frameCount)
		case "kimi":
			drawKimiLogo(scratch, protocol.ModeIdle, pal, 0, frameCount)
		case "glm":
			drawGLMLogo(scratch, protocol.ModeIdle, pal, 0, frameCount)
		default:
			drawCursorLogo(scratch, protocol.ModeIdle, pal, 0, frameCount)
		}

		minX, minY, maxX, maxY := Width, Height, -1, -1
		for y := 0; y < Height; y++ {
			for x := 0; x < Width; x++ {
				off := (y*Width + x) * Channels
				if scratch[off] != 0 || scratch[off+1] != 0 || scratch[off+2] != 0 {
					if x < minX {
						minX = x
					}
					if x > maxX {
						maxX = x
					}
					if y < minY {
						minY = y
					}
					if y > maxY {
						maxY = y
					}
				}
			}
		}
		if maxX >= minX && maxY >= minY {
			srcW := maxX - minX + 1
			srcH := maxY - minY + 1
			const maxDstW, maxDstH = 28, 24
			scale := math.Min(float64(maxDstW)/float64(srcW), float64(maxDstH)/float64(srcH))
			dstW := int(math.Round(float64(srcW) * scale))
			dstH := int(math.Round(float64(srcH) * scale))
			if dstW < 1 {
				dstW = 1
			}
			if dstH < 1 {
				dstH = 1
			}
			const tx, ty = 42, 44
			dstX0 := tx - dstW/2
			dstY0 := ty - dstH/2
			for dy := 0; dy < dstH; dy++ {
				sy0 := minY + (dy*srcH)/dstH
				sy1 := minY + ((dy+1)*srcH)/dstH
				if sy1 <= sy0 {
					sy1 = sy0 + 1
				}
				for dx := 0; dx < dstW; dx++ {
					sx0 := minX + (dx*srcW)/dstW
					sx1 := minX + ((dx+1)*srcW)/dstW
					if sx1 <= sx0 {
						sx1 = sx0 + 1
					}
					// Prefer the cell center; fall back to any lit pixel so thin strokes aren't lost.
					cx, cy := (sx0+sx1)/2, (sy0+sy1)/2
					coff := (cy*Width + cx) * Channels
					if scratch[coff] != 0 || scratch[coff+1] != 0 || scratch[coff+2] != 0 {
						setPixel(frame, dstX0+dx, dstY0+dy+bob, rgb{scratch[coff], scratch[coff+1], scratch[coff+2]})
						continue
					}
					found := false
					for sy := sy0; sy < sy1 && !found; sy++ {
						for sx := sx0; sx < sx1; sx++ {
							off := (sy*Width + sx) * Channels
							if scratch[off] != 0 || scratch[off+1] != 0 || scratch[off+2] != 0 {
								setPixel(frame, dstX0+dx, dstY0+dy+bob, rgb{scratch[off], scratch[off+1], scratch[off+2]})
								found = true
								break
							}
						}
					}
				}
			}
		}
	}

	// Blanket tucked over the lower body, with a lighter fold line.
	drawRect(frame, 50, 52+bob, 54, 14, blanket)
	drawRect(frame, 50, 52+bob, 54, 2, blanketHi)

	// Floating Zs.
	z1 := (frameIdx * 2) % 12
	z2 := (frameIdx*2 + 6) % 12
	drawText(frame, 64, 46-z1, "Z", 1, pal.bright)
	drawText(frame, 76, 40-z2, "Z", 1, pal.accent)
}
