package main

import (
	"fmt"
	"html"
	"math"
	"strings"
)

type theme struct {
	Name     string
	BG       string
	Card     string
	CardEdge string
	Ink      string
	Muted    string
	Line     string
	Blue     string
	Teal     string
	Human    string
	AI       string
	System   string
	BadgeInk string
	Soft     string
}

var light = theme{
	Name: "light", BG: "#F6F7FA", Card: "#FFFFFF", CardEdge: "#D1D7E0",
	Ink: "#050B14", Muted: "#3A475B", Line: "#C5CDD8",
	Blue: "#3F8FC9", Teal: "#2FA094",
	Human: "#7D4A22", AI: "#1B6B64", System: "#2E6FA3",
	BadgeInk: "#FFFFFF", Soft: "#EEF0F4",
}

var dark = theme{
	Name: "dark", BG: "#050B14", Card: "#0E1724", CardEdge: "#243044",
	Ink: "#F6F7FA", Muted: "#C5CDD8", Line: "#3A475B",
	Blue: "#5AA6D6", Teal: "#45BEB0",
	Human: "#E0B184", AI: "#45BEB0", System: "#8EC4E6",
	BadgeInk: "#050B14", Soft: "#152033",
}

const (
	canvasW = 1200
	canvasH = 840
	cardW   = 262
	cardH   = 286
	gap     = 24
	marginX = 40
	row1Y   = 160
	row2Y   = 500
)

func renderSVG(pipe Pipeline, t theme) string {
	var b strings.Builder
	n := len(pipe.Stages)
	fmt.Fprintf(&b, "<svg xmlns=\"http://www.w3.org/2000/svg\" width=\"%d\" height=\"%d\" viewBox=\"0 0 %d %d\" role=\"img\" aria-labelledby=\"title desc\">\n", canvasW, canvasH, canvasW, canvasH)
	fmt.Fprintf(&b, "  <title id=\"title\">%s</title>\n", esc(pipe.Title))
	fmt.Fprintf(&b, "  <desc id=\"desc\">%s</desc>\n", esc(altText(pipe)))
	b.WriteString(styleBlock(t, n))
	fmt.Fprintf(&b, "  <rect width=\"%d\" height=\"%d\" rx=\"28\" fill=\"%s\"/>\n", canvasW, canvasH, t.BG)
	b.WriteString("  <defs>\n")
	b.WriteString("    <linearGradient id=\"brand\" x1=\"0\" y1=\"0\" x2=\"1\" y2=\"1\">\n")
	fmt.Fprintf(&b, "      <stop offset=\"0\" stop-color=\"%s\"/>\n", "#3F8FC9")
	fmt.Fprintf(&b, "      <stop offset=\"1\" stop-color=\"%s\"/>\n", "#45BEB0")
	b.WriteString("    </linearGradient>\n")
	b.WriteString("  </defs>\n")
	b.WriteString("  <rect x=\"40\" y=\"36\" width=\"8\" height=\"72\" rx=\"4\" fill=\"url(#brand)\"/>\n")
	fmt.Fprintf(&b, "  <text x=\"64\" y=\"62\" class=\"kicker\">APEX NERD LABS</text>\n")
	fmt.Fprintf(&b, "  <text x=\"64\" y=\"96\" class=\"hero\">%s</text>\n", esc(pipe.Title))
	if pipe.Subtitle != "" {
		fmt.Fprintf(&b, "  <text x=\"64\" y=\"126\" class=\"sub\">%s</text>\n", esc(pipe.Subtitle))
	}
	b.WriteString(legend(t))

	positions := make([][2]int, n)
	for i := range pipe.Stages {
		positions[i] = cardPos(i, n)
	}
	b.WriteString(connectors(positions, t))
	b.WriteString(traveler(positions, t))
	for i, s := range pipe.Stages {
		b.WriteString(card(i, s, positions[i][0], positions[i][1], t))
	}
	b.WriteString("</svg>\n")
	return b.String()
}

func altText(pipe Pipeline) string {
	parts := make([]string, len(pipe.Stages))
	for i, s := range pipe.Stages {
		parts[i] = fmt.Sprintf("%d. %s", i+1, s.Title)
	}
	return "Animated diagram of the issue factory pipeline: " + strings.Join(parts, "; ") + "."
}

func cardPos(i, n int) [2]int {
	top := (n + 1) / 2
	if n <= 4 {
		top = n
	}
	if i < top {
		return [2]int{marginX + i*(cardW+gap), row1Y}
	}
	j := i - top
	return [2]int{marginX + j*(cardW+gap), row2Y}
}

func styleBlock(t theme, n int) string {
	var b strings.Builder
	b.WriteString("  <style>\n")
	b.WriteString("    text { font-family: -apple-system, BlinkMacSystemFont, \"Segoe UI\", Helvetica, Arial, sans-serif; }\n")
	fmt.Fprintf(&b, "    .kicker { fill: %s; font-size: 15px; font-weight: 700; letter-spacing: 1.6px; }\n", t.Teal)
	fmt.Fprintf(&b, "    .hero { fill: %s; font-size: 34px; font-weight: 700; }\n", t.Ink)
	fmt.Fprintf(&b, "    .sub { fill: %s; font-size: 18px; }\n", t.Muted)
	fmt.Fprintf(&b, "    .title { fill: %s; font-size: 22px; font-weight: 700; }\n", t.Ink)
	fmt.Fprintf(&b, "    .body { fill: %s; font-size: 16px; }\n", t.Muted)
	fmt.Fprintf(&b, "    .num { fill: %s; font-size: 16px; font-weight: 700; }\n", t.BadgeInk)
	fmt.Fprintf(&b, "    .actor { font-size: 13px; font-weight: 700; letter-spacing: 0.6px; }\n")
	fmt.Fprintf(&b, "    .legend { fill: %s; font-size: 14px; font-weight: 600; }\n", t.Muted)
	fmt.Fprintf(&b, "    .card { fill: %s; stroke: %s; stroke-width: 1.5; }\n", t.Card, t.CardEdge)
	fmt.Fprintf(&b, "    .link { fill: none; stroke: %s; stroke-width: 3; stroke-linecap: round; }\n", t.Line)
	b.WriteString("    .stage { opacity: 1; }\n")
	b.WriteString("    .ring { fill: none; stroke: url(#brand); stroke-width: 3; opacity: 0; }\n")
	dur := n * 2
	fmt.Fprintf(&b, "    .stage, .ring { animation-duration: %ds; animation-timing-function: ease-in-out; animation-iteration-count: infinite; }\n", dur)

	b.WriteString("    .ring { animation-name: glow; }\n")
	for i := 0; i < n; i++ {
		fmt.Fprintf(&b, "    .s%d { animation-delay: %ds; }\n", i, i*2)
	}
	b.WriteString("    @keyframes lift {\n")
	b.WriteString("      0%, 100% { opacity: 0.78; }\n")
	b.WriteString("      4%, 12% { opacity: 1; }\n")
	b.WriteString("      18% { opacity: 0.78; }\n")
	b.WriteString("    }\n")
	b.WriteString("    @keyframes glow {\n")
	b.WriteString("      0%, 100% { opacity: 0; }\n")
	b.WriteString("      4%, 12% { opacity: 1; }\n")
	b.WriteString("      18% { opacity: 0; }\n")
	b.WriteString("    }\n")
	fmt.Fprintf(&b, "    .traveler { animation: none; }\n")
	b.WriteString("    @media (prefers-reduced-motion: reduce) {\n")
	b.WriteString("      .stage, .ring { animation: none; }\n")

	b.WriteString("      .ring { opacity: 0; }\n")
	b.WriteString("      .traveler { display: none; }\n")
	b.WriteString("    }\n")
	b.WriteString("  </style>\n")
	return b.String()
}

func legend(t theme) string {
	items := []struct {
		label string
		color string
	}{
		{"Human", t.Human},
		{"AI", t.AI},
		{"System", t.System},
	}
	var b strings.Builder
	x := 860
	for _, it := range items {
		fmt.Fprintf(&b, "  <circle cx=\"%d\" cy=\"78\" r=\"6\" fill=\"%s\"/>\n", x, it.color)
		fmt.Fprintf(&b, "  <text x=\"%d\" y=\"83\" class=\"legend\">%s</text>\n", x+14, it.label)
		x += 100
	}
	return b.String()
}

func connectors(pos [][2]int, t theme) string {
	var b strings.Builder
	for i := 0; i < len(pos)-1; i++ {
		a, c := pos[i], pos[i+1]
		if a[1] == c[1] && c[0] > a[0] {
			x1 := a[0] + cardW
			x2 := c[0]
			y := a[1] + cardH/2
			fmt.Fprintf(&b, "  <path class=\"link\" d=\"M %d %d H %d\"/>\n", x1, y, x2)
			continue
		}
		// Drop from the right end of the first row, across, and into the start of the next row.
		y := a[1] + cardH/2
		right := canvasW - 22
		mid := (a[1] + cardH + c[1]) / 2
		x2 := c[0] + cardW/2
		fmt.Fprintf(&b, "  <path class=\"link\" d=\"M %d %d H %d V %d H %d V %d\"/>\n", a[0]+cardW, y, right, mid, x2, c[1])
	}
	return b.String()
}

func traveler(pos [][2]int, t theme) string {
	if len(pos) == 0 {
		return ""
	}
	var d strings.Builder
	startX := pos[0][0] + cardW/2
	startY := pos[0][1] + cardH/2
	fmt.Fprintf(&d, "M %d %d", startX, startY)
	for i := 0; i < len(pos)-1; i++ {
		a, c := pos[i], pos[i+1]
		if a[1] == c[1] {
			fmt.Fprintf(&d, " H %d", c[0]+cardW/2)
			continue
		}
		y := a[1] + cardH/2
		right := canvasW - 22
		mid := (a[1] + cardH + c[1]) / 2
		fmt.Fprintf(&d, " H %d V %d H %d V %d", right, mid, c[0]+cardW/2, c[1]+cardH/2)
		_ = y
	}
	dur := len(pos) * 2
	var b strings.Builder
	fmt.Fprintf(&b, "  <circle class=\"traveler\" r=\"7\" fill=\"%s\" stroke=\"%s\" stroke-width=\"3\">\n", t.Teal, t.BG)
	fmt.Fprintf(&b, "    <animateMotion dur=\"%ds\" repeatCount=\"indefinite\" path=\"%s\"/>\n", dur, d.String())
	b.WriteString("  </circle>\n")
	return b.String()
}

func card(i int, s Stage, x, y int, t theme) string {
	var b strings.Builder
	fmt.Fprintf(&b, "  <g class=\"stage s%d\">\n", i)
	fmt.Fprintf(&b, "    <rect class=\"card\" x=\"%d\" y=\"%d\" width=\"%d\" height=\"%d\" rx=\"18\"/>\n", x, y, cardW, cardH)
	fmt.Fprintf(&b, "    <rect class=\"ring s%d\" x=\"%d\" y=\"%d\" width=\"%d\" height=\"%d\" rx=\"18\"/>\n", i, x, y, cardW, cardH)
	fmt.Fprintf(&b, "    <circle cx=\"%d\" cy=\"%d\" r=\"18\" fill=\"url(#brand)\"/>\n", x+32, y+34)
	fmt.Fprintf(&b, "    <text x=\"%d\" y=\"%d\" class=\"num\" text-anchor=\"middle\">%d</text>\n", x+32, y+40, i+1)
	b.WriteString(icon(s.Icon, x+cardW-52, y+18, t))
	titleLines := wrap(s.Title, 20)
	ty := y + 92
	for _, line := range titleLines {
		fmt.Fprintf(&b, "    <text x=\"%d\" y=\"%d\" class=\"title\">%s</text>\n", x+22, ty, esc(line))
		ty += 28
	}
	desc := s.Description
	for _, line := range wrap(desc, 28) {
		fmt.Fprintf(&b, "    <text x=\"%d\" y=\"%d\" class=\"body\">%s</text>\n", x+22, ty+6, esc(line))
		ty += 22
	}
	label, color := actorStyle(s.Actor, t)
	pillW := actorPillWidth(label)
	fmt.Fprintf(&b, "    <rect x=\"%d\" y=\"%d\" width=\"%d\" height=\"26\" rx=\"13\" fill=\"%s\" opacity=\"0.16\"/>\n", x+22, y+cardH-42, pillW, color)
	fmt.Fprintf(&b, "    <text x=\"%.1f\" y=\"%d\" class=\"actor\" text-anchor=\"middle\" fill=\"%s\">%s</text>\n", float64(x+22)+float64(pillW)/2, y+cardH-24, color, label)
	b.WriteString("  </g>\n")
	return b.String()
}

// actorPillWidth estimates the rendered width of a bold uppercase label and
// reserves the same horizontal padding on both sides.
func actorPillWidth(label string) int {
	const padding = 12.0
	const letterSpacing = 0.6
	width := 0.0
	for _, r := range label {
		switch r {
		case 'I', 'J':
			width += 4.0
		case 'M', 'W':
			width += 12.0
		default:
			width += 9.0
		}
		width += letterSpacing
	}
	return int(math.Ceil(width + 2*padding))
}

func actorStyle(actor string, t theme) (string, string) {
	switch actor {
	case "ai":
		return "AI", t.AI
	case "human":
		return "HUMAN", t.Human
	default:
		return "SYSTEM", t.System
	}
}

func icon(name string, x, y int, t theme) string {
	stroke := t.Blue
	var inner string
	switch name {
	case "inbox":
		inner = "<path d=\"M4 13h4l2 3h4l2-3h4v5H4z\"/><path d=\"M6 13l2-7h8l2 7\"/>"
	case "branch":
		inner = "<circle cx=\"7\" cy=\"6\" r=\"2.2\"/><circle cx=\"7\" cy=\"18\" r=\"2.2\"/><circle cx=\"17\" cy=\"9\" r=\"2.2\"/><path d=\"M7 8.2v7.6M7 12h6a4 4 0 0 0 4-4\"/>"
	case "code":
		inner = "<path d=\"M9 7l-5 5 5 5M15 7l5 5-5 5\"/>"
	case "pull-request":
		inner = "<circle cx=\"7\" cy=\"6\" r=\"2.2\"/><circle cx=\"7\" cy=\"18\" r=\"2.2\"/><circle cx=\"17\" cy=\"18\" r=\"2.2\"/><path d=\"M7 8.2v7.6M17 15.8V10a3 3 0 0 0-3-3h-3\"/><path d=\"M13 5l-2 2 2 2\"/>"
	case "review":
		inner = "<circle cx=\"11\" cy=\"11\" r=\"5.5\"/><path d=\"M15.2 15.2L20 20\"/>"
	case "person":
		inner = "<circle cx=\"12\" cy=\"8\" r=\"3\"/><path d=\"M5.5 19c1.2-3.2 3.4-4.8 6.5-4.8S17.3 15.8 18.5 19\"/>"
	case "merge":
		inner = "<circle cx=\"7\" cy=\"6\" r=\"2.2\"/><circle cx=\"7\" cy=\"18\" r=\"2.2\"/><circle cx=\"17\" cy=\"12\" r=\"2.2\"/><path d=\"M7 8.2v7.6M7 12h5.2a4.6 4.6 0 0 1 4.6 0\"/>"
	default:
		inner = "<circle cx=\"12\" cy=\"12\" r=\"6\"/>"
	}
	return fmt.Sprintf("    <g transform=\"translate(%d %d)\" fill=\"none\" stroke=\"%s\" stroke-width=\"1.8\" stroke-linecap=\"round\" stroke-linejoin=\"round\"><rect x=\"0\" y=\"0\" width=\"34\" height=\"34\" rx=\"10\" fill=\"%s\" stroke=\"none\"/>%s</g>\n", x, y, stroke, t.Soft, scaleIcon(inner))
}

func scaleIcon(inner string) string {
	return "<g transform=\"translate(5 5)\">" + inner + "</g>"
}

func wrap(text string, width int) []string {
	words := strings.Fields(text)
	if len(words) == 0 {
		return nil
	}
	var lines []string
	cur := words[0]
	for _, w := range words[1:] {
		if len([]rune(cur))+1+len([]rune(w)) <= width {
			cur += " " + w
			continue
		}
		lines = append(lines, cur)
		cur = w
	}
	lines = append(lines, cur)
	return lines
}

func esc(s string) string {
	return html.EscapeString(s)
}
