package render

import (
	"fmt"
	"math"
	"strings"
	"time"

	"github.com/ronan-s1/cursor-minitoo/internal/protocol"
)

const (
	Width     = 128
	Height    = 128
	Channels  = 3
	FrameSize = Width * Height * Channels
)

type rgb [3]byte

type palette struct {
	accent rgb
	bright rgb
	dim    rgb
}

var palettes = map[protocol.Mode]palette{
	protocol.ModeIdle: {
		accent: rgb{46, 105, 78},
		bright: rgb{150, 190, 171},
		dim:    rgb{18, 43, 31},
	},
	protocol.ModeWorking: {
		accent: rgb{66, 245, 158},
		bright: rgb{224, 255, 238},
		dim:    rgb{16, 66, 45},
	},
	protocol.ModeDone: {
		accent: rgb{56, 214, 245},
		bright: rgb{255, 236, 179},
		dim:    rgb{24, 68, 82},
	},
	protocol.ModeError: {
		accent: rgb{255, 75, 78},
		bright: rgb{255, 230, 225},
		dim:    rgb{85, 20, 24},
	},
	protocol.ModeApprove: {
		accent: rgb{255, 190, 40},
		bright: rgb{255, 250, 220},
		dim:    rgb{92, 62, 12},
	},
	protocol.ModeMeeting: {
		accent: rgb{186, 118, 255},
		bright: rgb{242, 232, 255},
		dim:    rgb{58, 30, 92},
	},
}

// Options configures frame rendering, compression, and packet timing.
type Options struct {
	FrameCount  int
	SpeedMs     int
	UseZstdCLI  bool
	ZstdCLIPath string
}

func (o Options) withDefaults() Options {
	if o.FrameCount == 0 {
		o.FrameCount = 8
	}
	if o.SpeedMs == 0 {
		o.SpeedMs = 125
	}
	if o.ZstdCLIPath == "" {
		o.ZstdCLIPath = "zstd"
	}
	return o
}

// RenderFrames draws frameCount 128x128 RGB888 frames for the given DisplaySnapshot.
func RenderFrames(snap protocol.DisplaySnapshot, frameCount int) ([][]byte, error) {
	if frameCount < 1 || frameCount > 32 {
		return nil, fmt.Errorf("frameCount must be 1..32, got %d", frameCount)
	}
	mode := snap.Mode
	if mode == "" {
		mode = protocol.ModeIdle
	}
	pal, ok := palettes[mode]
	if !ok {
		return nil, fmt.Errorf("unsupported display mode: %q", mode)
	}

	frames := make([][]byte, 0, frameCount)
	label := string(mode)
	if mode == protocol.ModeApprove {
		label = "APPROVE?"
	}
	subline := sublineFor(snap)
	footer := truncate(sanitizeText(snap.Workspace), 18)
	if mode == protocol.ModeApprove {
		footer = "CHECK CURSOR"
	} else if mode == protocol.ModeMeeting {
		if footer == "" {
			footer = "JOIN CALL"
		}
	} else if footer == "" {
		if mode == protocol.ModeIdle {
			footer = "READY"
		} else {
			footer = "CURSOR"
		}
	}
	badge := badgeFor(snap)

	for i := 0; i < frameCount; i++ {
		frame := make([]byte, FrameSize)
		phase := float64(i) / float64(frameCount)
		pulse := (math.Sin(phase*math.Pi*2) + 1) / 2

		// Steady border (no flashing).
		borderColor := pal.dim
		if mode == protocol.ModeError || mode == protocol.ModeApprove || mode == protocol.ModeMeeting {
			borderColor = pal.accent
		}
		drawBorder(frame, borderColor)

		// Header row.
		headerTitle := "CURSOR"
		if mode == protocol.ModeMeeting {
			headerTitle = "CALENDAR"
		} else if mode != protocol.ModeIdle {
			if fam := protocol.ModelFamily(snap.Model); fam != "" {
				headerTitle = strings.ToUpper(fam)
			}
		}
		drawText(frame, 10, 9, headerTitle, 1, pal.bright)
		badgeW := textWidth(badge, 1)
		drawText(frame, Width-10-badgeW, 9, badge, 1, pal.accent)
		drawRect(frame, 10, 19, 108, 1, pal.dim)

		// Center model-specific pixel-art mascot / logo animation.
		drawModelMascot(frame, snap, mode, pal, i, frameCount)

		// Primary state label (compact scale 1).
		drawCenteredText(frame, 84, label, 1, pal.bright)

		// Secondary line (active count / status detail).
		drawCenteredText(frame, 95, subline, 1, pal.accent)

		// Steady accent bar (no flashing).
		drawRect(frame, 14, 106, 100, 3, pal.dim)
		barW := 16
		switch mode {
		case protocol.ModeWorking:
			barW = 24 + int(math.Round(pulse*76))
		case protocol.ModeDone, protocol.ModeError, protocol.ModeApprove, protocol.ModeMeeting:
			barW = 100
		case protocol.ModeIdle:
			barW = 12
		}
		drawRect(frame, 14, 106, barW, 3, pal.accent)

		// Workspace / repo footer.
		drawCenteredText(frame, 114, footer, 1, pal.bright)

		frames = append(frames, frame)
	}
	return frames, nil
}

// RenderPacketFile renders frames, compresses them with zstd, and wraps them in a MiniToo 0x8b packet file.
func RenderPacketFile(snap protocol.DisplaySnapshot, opts Options) ([]byte, error) {
	opts = opts.withDefaults()
	frames, err := RenderFrames(snap, opts.FrameCount)
	if err != nil {
		return nil, err
	}
	compressed, err := CompressFrames(frames, CompressOptions{
		UseCLI:  opts.UseZstdCLI,
		CLIPath: opts.ZstdCLIPath,
	})
	if err != nil {
		return nil, err
	}
	return BuildPacketFile(compressed, opts.FrameCount, opts.SpeedMs)
}

func badgeFor(snap protocol.DisplaySnapshot) string {
	switch snap.Mode {
	case protocol.ModeMeeting:
		if !snap.MeetingStart.IsZero() {
			return strings.ToUpper(snap.MeetingStart.Local().Format(time.Kitchen))
		}
		return "SOON"
	case protocol.ModeApprove:
		if snap.ActiveAgents > 1 {
			return fmt.Sprintf("%d WAIT", snap.ActiveAgents)
		}
		return "WAIT"
	case protocol.ModeWorking:
		n := snap.ActiveAgents
		if n < 1 {
			n = 1
		}
		return fmt.Sprintf("%d RUN", n)
	case protocol.ModeError:
		return "ERR"
	case protocol.ModeDone:
		return "DONE"
	default:
		return "IDLE"
	}
}

func sublineFor(snap protocol.DisplaySnapshot) string {
	switch snap.Mode {
	case protocol.ModeMeeting:
		if snap.Detail != "" {
			return truncate(sanitizeText(snap.Detail), 18)
		}
		return "STARTING SOON"
	case protocol.ModeApprove:
		if snap.Detail != "" {
			return truncate(sanitizeText(snap.Detail), 18)
		}
		return "ACTION NEEDED"
	case protocol.ModeWorking:
		n := snap.ActiveAgents
		if n <= 1 {
			if snap.Detail != "" {
				return truncate(sanitizeText(snap.Detail), 18)
			}
			return "1 AGENT ACTIVE"
		}
		return fmt.Sprintf("%d AGENTS ACTIVE", n)
	case protocol.ModeError:
		if snap.Detail != "" {
			return truncate("FAIL: "+sanitizeText(snap.Detail), 18)
		}
		return "CHECK CURSOR"
	case protocol.ModeDone:
		return "TURN COMPLETE"
	default:
		return "MONITORING"
	}
}

func sanitizeText(s string) string {
	s = strings.ToUpper(strings.TrimSpace(s))
	var b strings.Builder
	b.Grow(len(s))
	for _, r := range s {
		if _, ok := font5x7[r]; ok {
			b.WriteRune(r)
		} else {
			b.WriteRune(' ')
		}
	}
	return strings.TrimSpace(b.String())
}

func truncate(s string, max int) string {
	if len(s) <= max {
		return s
	}
	return s[:max]
}

func drawModeIcon(frame []byte, mode protocol.Mode, color rgb, frameIdx, frameCount int) {
	switch mode {
	case protocol.ModeWorking:
		// Animated orbiting dot inside the center circle.
		angle := (float64(frameIdx) / float64(frameCount)) * math.Pi * 2
		dx := int(math.Round(math.Cos(angle) * 6))
		dy := int(math.Round(math.Sin(angle) * 6))
		drawCircle(frame, 64+dx, 50+dy, 3, color)
		drawCircle(frame, 64, 50, 2, color)
	case protocol.ModeError:
		// Exclamation mark.
		drawRect(frame, 62, 39, 5, 14, color)
		drawRect(frame, 62, 56, 5, 5, color)
	case protocol.ModeDone:
		// Checkmark.
		for i := 0; i < 6; i++ {
			drawRect(frame, 55+i, 50+i, 3, 3, color)
		}
		for i := 0; i < 11; i++ {
			drawRect(frame, 60+i, 55-i, 3, 3, color)
		}
	case protocol.ModeApprove:
		// Scaled '?' icon centered in emblem.
		drawText(frame, 59, 43, "?", 2, color)
	case protocol.ModeIdle:
		// Calm horizontal bar.
		drawRect(frame, 58, 49, 13, 3, color)
	}
}

func setPixel(frame []byte, x, y int, c rgb) {
	if x < 0 || y < 0 || x >= Width || y >= Height {
		return
	}
	off := (y*Width + x) * Channels
	frame[off] = c[0]
	frame[off+1] = c[1]
	frame[off+2] = c[2]
}

func drawRect(frame []byte, x, y, w, h int, c rgb) {
	for yy := y; yy < y+h; yy++ {
		for xx := x; xx < x+w; xx++ {
			setPixel(frame, xx, yy, c)
		}
	}
}

func drawCircle(frame []byte, cx, cy, radius int, c rgb) {
	r2 := radius * radius
	for y := cy - radius; y <= cy+radius; y++ {
		dy := y - cy
		for x := cx - radius; x <= cx+radius; x++ {
			dx := x - cx
			if dx*dx+dy*dy <= r2 {
				setPixel(frame, x, y, c)
			}
		}
	}
}

func drawRing(frame []byte, cx, cy, radius int, c rgb, thickness int) {
	outer := radius * radius
	innerR := radius - thickness
	if innerR < 0 {
		innerR = 0
	}
	inner := innerR * innerR
	for y := cy - radius; y <= cy+radius; y++ {
		dy := y - cy
		for x := cx - radius; x <= cx+radius; x++ {
			dx := x - cx
			d2 := dx*dx + dy*dy
			if d2 <= outer && d2 >= inner {
				setPixel(frame, x, y, c)
			}
		}
	}
}

func drawBorder(frame []byte, c rgb) {
	drawRect(frame, 4, 4, 120, 2, c)
	drawRect(frame, 4, 122, 120, 2, c)
	drawRect(frame, 4, 4, 2, 120, c)
	drawRect(frame, 122, 4, 2, 120, c)
}

func textWidth(value string, scale int) int {
	n := len([]rune(value))
	if n == 0 {
		return 0
	}
	return n*6*scale - scale
}

func drawText(frame []byte, x, y int, value string, scale int, c rgb) {
	cursor := x
	for _, r := range strings.ToUpper(value) {
		g := glyphFor(r)
		for row := 0; row < len(g); row++ {
			for col := 0; col < len(g[row]); col++ {
				if g[row][col] == '1' {
					drawRect(frame, cursor+col*scale, y+row*scale, scale, scale, c)
				}
			}
		}
		cursor += 6 * scale
	}
}

func drawCenteredText(frame []byte, y int, value string, scale int, c rgb) {
	w := textWidth(value, scale)
	x := (Width - w) / 2
	drawText(frame, x, y, value, scale, c)
}
