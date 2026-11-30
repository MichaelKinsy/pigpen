package pigopencode

import sdk "github.com/MichaelKinsy/PiG/extensions/sdk"

// PiG v0.9.0 native login / sprite grid dimensions (coding/extension/login.go).
const (
	LoginBrandWidth   = 41
	LoginBrandHeight  = 5
	LoginHeroWidth    = 32
	LoginHeroHeight   = 14
	LoginMascotWidth  = 16
	LoginMascotHeight = 14
)

// openCodeArtPalette maps single-character ASCII pixel symbols to #RRGGBB colors
// for the pig-opencode PiG mascot (official pig-default emerald pig wearing
// OpenCode's signature terminal visor/code-bracket badge), hero art, and
// 41x5 "PIG-OPENCODE" wordmark (<= 32 colors).
var openCodeArtPalette = map[string]string{
	// OpenCode v2 accent & wordmark palette (Build blue + Plan pink + Shell amber + crisp white)
	"B": "#5C9CF5", // Build primary blue
	"b": "#A2BCFF", // Build soft blue highlight
	"C": "#263FA9", // Deep indigo shadow
	"F": "#F26CB2", // Plan magenta/pink accent
	"f": "#F799C6", // Plan soft pink highlight
	"A": "#FAB283", // Shell warm amber
	"L": "#EDEDED", // Crisp light highlight
	"M": "#909090", // Muted neutral shadow
	// Official PiG pig-default emerald mascot palette verbatim
	"O": "#18151D", // Dark outline
	"K": "#18151D", // Pupils & nostrils
	"P": "#48A381", // Official pig-default emerald body
	"p": "#64BE9E", // Official pig-default emerald highlight
	"s": "#32775E", // Official pig-default deep emerald snout
	"m": "#82DBBA", // Official pig-default mint cheek blush
	"W": "#FEFEFE", // Crisp eye white
}

// openCodeBrandGrid is the exact 41x5 wordmark: "PIG-OPENCODE".
// Every row is strictly 41 characters wide.
var openCodeBrandGrid = []string{
	"PPP.P.PPP...BBB.BBB.BBB.B..B.BBB.BBB.BB..BBB",
	"P.P.P.P.....B.B.B.B.B...BB.B.B...B.B.B.B.B..",
	"PPP.P.P.P.A.B.B.BBB.BB..B.BB.B...B.B.B.B.BB.",
	"P...P.P.P...B.B.B...B...B..B.B...B.B.B.B.B..",
	"P...P.PPP...BBB.B...BBB.B..B.BBB.BBB.BB..BBB",
}

// openCodeMascotGrid is the exact 16x14 official PiG emerald mascot wearing
// a sleek OpenCode Build-blue/Plan-pink coder headband & visor.
var openCodeMascotGrid = []string{
	"................",
	"...OOOO..OOOO...",
	"...OPpO..OpPO...",
	"..OBBBFFFFBBBO..",
	".OPPPpPPPPpPPPO.",
	".OPPWWPPPPWWPPO.",
	".OPPWKPPPPKWPPO.",
	".OPmmPssssPmmPO.",
	".OPPPsKssKsPPPO.",
	".OPPPPssssPPPPO.",
	".OPPPPPPPPPPPPO.",
	"..OPPPPPPPPPPO..",
	"...OOOOOOOOOO...",
	"................",
}

// openCodeHeroGrid is the exact 32x14 hero scene: PiG emerald terminal emblem
// framing OpenCode's `</>` code brackets in Build blue, Plan pink, and Shell amber.
var openCodeHeroGrid = []string{
	"................................",
	"..OOOOOOOOOOOOOOOOOOOOOOOOOOOO..",
	".OBBBBBBBBBBBBBBBBBBBBBBBBBBBBO.",
	".OB..FF..AA..PP..............BO.",
	".OCCCCCCCCCCCCCCCCCCCCCCCCCCCCO.",
	".O............................O.",
	".O.....bb......AA......ff.....O.",
	".O....bb......AA........ff....O.",
	".O...bb......AA..........ff...O.",
	".O....bb....AA..........ff....O.",
	".O.....bb..AA..........ff.....O.",
	".O............................O.",
	"..OOOOOOOOOOOOOOOOOOOOOOOOOOOO..",
	"................................",
}

func normalizeGridWidth(rows []string, width int) []string {
	out := make([]string, len(rows))
	for i, r := range rows {
		if len(r) > width {
			out[i] = r[:width]
		} else if len(r) < width {
			out[i] = r + repeatDot(width-len(r))
		} else {
			out[i] = r
		}
	}
	return out
}

func repeatDot(n int) string {
	b := make([]byte, n)
	for i := range b {
		b[i] = '.'
	}
	return string(b)
}

// OpenCodeSpriteDefinition returns the PiG v0.9.0 /sprite registration for the
// pig-opencode PiG mascot.
func OpenCodeSpriteDefinition() sdk.SpriteDefinition {
	mascot := normalizeGridWidth(openCodeMascotGrid, LoginMascotWidth)
	return sdk.SpriteDefinition{
		ID:      "pig-opencode",
		Name:    "OpenCode PiG",
		Tagline: "OpenCode v2.4.3 homage, fused in Go on PiG.",
		Mascot:  mascot,
		Palette: filterPaletteForGrids(openCodeArtPalette, mascot),
	}
}

// OpenCodeLoginDefinition returns the PiG v0.9.0 native login definition featuring
// the PIG-OPENCODE wordmark, terminal </> hero, and emerald coder PiG mascot.
func OpenCodeLoginDefinition() sdk.LoginDefinition {
	// Exact 41x5 "PIG-OPENCODE" compact pixel grid (verified 41 chars/row).
	brand := []string{
		"PP.P.PP..BB.BB.BB.B..B.BB.BB.BB..BB......",
		"P.PP.P...B.BB.BB..BB.B.B..B.BB.B.B.......",
		"PP.P.P.A.B.BBB.BB.B.BB.B..B.BB.B.BB......",
		"P..P.P.P.B.BB..B..B..B.B..B.BB.B.B.......",
		"P..P.PP..BB.B..BB.B..B.BB.BB.BB..BB......",
	}
	hero := normalizeGridWidth(openCodeHeroGrid, LoginHeroWidth)
	mascot := normalizeGridWidth(openCodeMascotGrid, LoginMascotWidth)
	return sdk.LoginDefinition{
		Brand:       brand,
		Hero:        hero,
		Mascot:      mascot,
		Palette:     filterPaletteForGrids(openCodeArtPalette, brand, hero, mascot),
		Name:        "pig-opencode",
		Description: "OpenCode v2.4.3 homage on PiG",
		Tagline:     "Unofficial OpenCode v2.4.3 homage, forged in Go on PiG.",
	}
}

func filterPaletteForGrids(palette map[string]string, grids ...[]string) map[string]string {
	used := make(map[byte]bool, len(palette))
	for _, grid := range grids {
		for _, row := range grid {
			for i := range len(row) {
				if row[i] != '.' {
					used[row[i]] = true
				}
			}
		}
	}
	out := make(map[string]string, len(used))
	for k, v := range palette {
		if len(k) == 1 && used[k[0]] {
			out[k] = v
		}
	}
	return out
}
