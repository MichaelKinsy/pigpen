package surface

import sdk "github.com/MichaelKinsy/PiG/extensions/sdk"

// PiG v0.8.0 native login / sprite grid dimensions.
const (
	LoginBrandWidth   = 41
	LoginBrandHeight  = 5
	LoginHeroWidth    = 32
	LoginHeroHeight   = 14
	LoginMascotWidth  = 16
	LoginMascotHeight = 14
)

// hermesArtPalette maps single-character ASCII pixel symbols to #RRGGBB colors
// for the Hermes Winged-Helmet PiG mascot, ornate twin-serpent caduceus hero,
// and 5-stop metallic gold PIG-HERMES brand wordmark (19 colors, <= 32 limit).
// All greens match PiG's official pig-default emerald palette verbatim.
var hermesArtPalette = map[string]string{
	// Wordmark & metallic gold 5-stop ramp
	"S": "#FFF3B0", // bright gold specular highlight
	"G": "#FFD700", // pure Hermes gold
	"A": "#F5A623", // warm amber midtone
	"B": "#C87528", // burnished bronze
	"D": "#7A4414", // deep bronze shadow
	// Feathered wings 3-stop ramp
	"W": "#FEFEFE", // crisp white feather highlight & official PiG eye white
	"w": "#E2E8F0", // cool feather midtone
	"C": "#B8C4D4", // wing feather shadow
	// Official PiG pig-default emerald palette verbatim (shared with emerald serpent)
	"O": "#18151D", // crisp dark outline
	"K": "#18151D", // pupils & nostrils
	"P": "#48A381", // official pig-default emerald body
	"p": "#64BE9E", // official pig-default emerald highlight
	"s": "#32775E", // official pig-default deep emerald snout & shade
	"b": "#82DBBA", // official pig-default mint cheek blush
	// Second caduceus serpent (solar copper) & subtle gold aura
	"R": "#F97316", // solar amber serpent highlight
	"r": "#B45309", // deep copper serpent shade
	"L": "#4E4322", // subtle warm gold aura sparkle
}

// hermesBrandGrid is the 41x5 5-stop metallic gold wordmark: "PIG-HERMES".
var hermesBrandGrid = []string{
	"SSS.SSS.SSS.....S.S.SSS.SSS.S...S.SSS.SSS",
	"G.G..G..G.......G.G.G...G.G.GG.GG.G...G..",
	"AAA..A..A.G.GGG.AAA.AAA.AA..A.A.A.AAA.AAA",
	"B....B..B.B.....B.B.B...B.B.B...B.B.....B",
	"D...DDD.DDD.....D.D.DDD.D.D.D...D.DDD.DDD",
}

// hermesMascotGrid is the 16x14 official PiG logo face (coding/piglogin/art.go)
// crowned with Hermes's winged golden petasos helmet.
var hermesMascotGrid = []string{
	"WW....SSSS....WW",
	"Www..SGGGGS..wwW",
	".WwCSGAAAAGSCwW.",
	"..WOBBBBBBBBOW..",
	".OPPPpPPPPpPPPO.",
	".OPPWWPPPPWWPPO.",
	".OPPWKPPPPKWPPO.",
	".OPbbPssssPbbPO.",
	".OPPPsKssKsPPPO.",
	".OPPPPssssPPPPO.",
	".OPPPPPPPPPPPPO.",
	"..OPPPPPPPPPPO..",
	"...OOOOOOOOOO...",
	"................",
}

// hermesHeroGrid is the 32x14 hero scene: an ornate winged golden caduceus
// with intertwined PiG-emerald and solar-copper serpents.
var hermesHeroGrid = []string{
	"....L.......WW....WW.......L....",
	"..WWw......WwwSGGSwwW......wWW..",
	".WWwwW....WWwCGSSGCwWW....WwwWW.",
	"WWwwCCW..WWwCCGSGCwWW....WCCwwWW",
	".WwwCCCWWwCCC.BGB..CCCwWWCCCwwW.",
	"..WWCCCCwCC..pPGBrr..CCwCCCCWW..",
	"....WCCCC...PssGBrrR...CCCCW....",
	"......L.....s.PGB.rR.....L......",
	".............pPGBrr.............",
	"............r.RGB.Ps............",
	"............rr.GB.pP............",
	".............rrGBpP.............",
	"...............GB...............",
	"..............BSSB..............",
}

// HermesSpriteDefinition returns the PiG v0.8.0 /sprite registration for the
// Hermes Winged-Helmet PiG mascot.
func HermesSpriteDefinition() sdk.SpriteDefinition {
	mascot := append([]string(nil), hermesMascotGrid...)
	return sdk.SpriteDefinition{
		ID:      "hermes-pig",
		Name:    "Hermes PiG",
		Tagline: "Winged messenger, forged in Go.",
		Mascot:  mascot,
		Palette: filterPaletteForGrids(hermesArtPalette, mascot),
	}
}

// HermesLoginDefinition returns the PiG v0.8.0 native login definition featuring
// the PIG-HERMES gold wordmark, winged-helmet pig + caduceus hero, and mascot.
func HermesLoginDefinition() sdk.LoginDefinition {
	brand := append([]string(nil), hermesBrandGrid...)
	hero := append([]string(nil), hermesHeroGrid...)
	mascot := append([]string(nil), hermesMascotGrid...)
	return sdk.LoginDefinition{
		Brand:       brand,
		Hero:        hero,
		Mascot:      mascot,
		Palette:     filterPaletteForGrids(hermesArtPalette, brand, hero, mascot),
		Name:        "pig-hermes",
		Description: "Hermes Agent on PiG",
		Tagline:     "Winged messenger, forged in Go.",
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
