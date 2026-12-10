// Package evacuation is the Dynamic Evacuation Rule Engine. It estimates the
// shaking an earthquake causes at a site and turns that estimate into an
// alert level and evacuation guidance.
//
// The chain is: magnitude + depth + distance -> peak ground acceleration
// (Fukushima & Tanaka 1990) -> SIG-BMKG intensity class -> alert level.
// Every scientific component and every threshold lives in rules.json with
// its source, so the numbers can be audited and tuned without code changes.
//
// The package depends on the standard library only.
package evacuation

import (
	"bytes"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"regexp"
)

//go:embed rules.json
var defaultRulesJSON []byte

const (
	maxRulesBytes = 1 << 20
	// maxRadiusKM mirrors the public API limit for nearby queries.
	maxRadiusKM = 500.0

	modelGroundMotion = "fukushima_tanaka_1990"
	modelIntensity    = "worden_2012_pga"
)

var (
	keyRe   = regexp.MustCompile(`^[a-z][a-z0-9_]{0,31}$`)
	colorRe = regexp.MustCompile(`^#[0-9A-Fa-f]{6}$`)
)

// Rules is the complete, validated rule set.
type Rules struct {
	Version      string       `json:"version"`
	GroundMotion GroundMotion `json:"ground_motion"`
	Intensity    Intensity    `json:"intensity"`
	SIGScale     SIGScale     `json:"sig_scale"`
	DepthClasses DepthClasses `json:"depth_classes"`
	Levels       LevelSet     `json:"levels"`
	Tsunami      TsunamiRules `json:"tsunami_screening"`
	Policy       Policy       `json:"policy"`
	Disclaimer   string       `json:"disclaimer"`
}

// GroundMotion configures the PGA equation.
type GroundMotion struct {
	Model        string       `json:"model"`
	Basis        string       `json:"basis"`
	C1           float64      `json:"c1"`
	C2           float64      `json:"c2"`
	C3           float64      `json:"c3"`
	C4           float64      `json:"c4"`
	C5           float64      `json:"c5"`
	Validity     Validity     `json:"validity"`
	FiniteSource FiniteSource `json:"finite_source"`
}

// Validity is the range of the data the PGA equation was fitted to.
type Validity struct {
	Basis         string  `json:"basis"`
	MinMagnitude  float64 `json:"min_magnitude"`
	MaxMagnitude  float64 `json:"max_magnitude"`
	MaxDistanceKM float64 `json:"max_distance_km"`
}

// FiniteSource converts a point source into a distance to the rupture.
type FiniteSource struct {
	Enabled bool    `json:"enabled"`
	Basis   string  `json:"basis"`
	A       float64 `json:"a"`
	B       float64 `json:"b"`
}

// Intensity configures the PGA -> MMI conversion.
type Intensity struct {
	Model  string  `json:"model"`
	Basis  string  `json:"basis"`
	Low    Segment `json:"low"`
	Mid    Segment `json:"mid"`
	High   Upper   `json:"high"`
	MinMMI float64 `json:"min_mmi"`
	MaxMMI float64 `json:"max_mmi"`
}

// Segment is MMI = C1 + C2*log10(PGA) up to log10(PGA) = T1.
type Segment struct {
	C1 float64 `json:"c1"`
	C2 float64 `json:"c2"`
	T1 float64 `json:"t1"`
}

// Upper is MMI = C3 + C4*log10(PGA) above the Mid segment.
type Upper struct {
	C3 float64 `json:"c3"`
	C4 float64 `json:"c4"`
}

// SIGScale is the SIG-BMKG intensity scale.
type SIGScale struct {
	Basis   string     `json:"basis"`
	Classes []SIGClass `json:"classes"`
}

// SIGClass is one SIG-BMKG class; PGAGalMin is its inclusive lower bound.
type SIGClass struct {
	SIG       int     `json:"sig"`
	Name      string  `json:"name"`
	Color     string  `json:"color"`
	MMI       string  `json:"mmi"`
	PGAGalMin float64 `json:"pga_gal_min"`
	Impact    string  `json:"impact"`
}

// DepthClasses are the BMKG hypocentre depth classes.
type DepthClasses struct {
	Basis          string  `json:"basis"`
	ShallowBelowKM float64 `json:"shallow_below_km"`
	DeepAboveKM    float64 `json:"deep_above_km"`
}

// LevelSet is the application alert ladder.
type LevelSet struct {
	Basis string      `json:"basis"`
	List  []LevelRule `json:"list"`
}

// LevelRule is one alert level. MinSIG is the lowest SIG class that maps to
// it; a SIG class maps to the highest level whose MinSIG it reaches.
type LevelRule struct {
	ID        int      `json:"id"`
	Key       string   `json:"key"`
	Label     string   `json:"label"`
	Color     string   `json:"color"`
	TextColor string   `json:"text_color"`
	MinSIG    int      `json:"min_sig"`
	Headline  string   `json:"headline"`
	During    []string `json:"during"`
	After     []string `json:"after"`
}

// TsunamiRules is the tsunami potential screening and its guidance.
type TsunamiRules struct {
	Basis               string                 `json:"basis"`
	MinMagnitude        float64                `json:"min_magnitude"`
	MaxDepthKM          float64                `json:"max_depth_km"`
	OfficialLevels      []OfficialTsunamiLevel `json:"official_levels"`
	AdviceCoastal       string                 `json:"advice_coastal"`
	AdviceGeneral       string                 `json:"advice_general"`
	UnknownOffshoreNote string                 `json:"unknown_offshore_note"`
}

// OfficialTsunamiLevel documents a BMKG tsunami warning status. It is
// reference text only: the engine never computes these statuses.
type OfficialTsunamiLevel struct {
	Label        string `json:"label"`
	WaveHeight   string `json:"wave_height"`
	PublicAction string `json:"public_action"`
}

// Policy holds application defaults that are not scientific constants.
type Policy struct {
	Basis                string  `json:"basis"`
	ShakingWindowSeconds float64 `json:"shaking_window_seconds"`
	DefaultLookbackHours float64 `json:"default_lookback_hours"`
	DefaultRadiusKM      float64 `json:"default_radius_km"`
	DefaultMinMagnitude  float64 `json:"default_min_magnitude"`
}

func finite(v float64) bool { return !math.IsNaN(v) && !math.IsInf(v, 0) }

func allFinite(vs ...float64) bool {
	for _, v := range vs {
		if !finite(v) {
			return false
		}
	}
	return true
}

func blank(s string) bool { return len(bytes.TrimSpace([]byte(s))) == 0 }

// Parse decodes and validates a rule set and returns a ready Engine. Unknown
// fields are rejected so a typo in a threshold cannot silently disappear.
func Parse(data []byte) (*Engine, error) {
	if len(data) > maxRulesBytes {
		return nil, errors.New("evacuation: rules file too large")
	}
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	var r Rules
	if err := dec.Decode(&r); err != nil {
		return nil, fmt.Errorf("evacuation: decode rules: %w", err)
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		return nil, errors.New("evacuation: unexpected data after rules document")
	}
	if err := r.Validate(); err != nil {
		return nil, err
	}
	return &Engine{rules: r}, nil
}

// Default returns the Engine for the rules embedded in the binary.
func Default() (*Engine, error) { return Parse(defaultRulesJSON) }

// LoadFile reads, decodes and validates a rule set from disk.
func LoadFile(path string) (*Engine, error) {
	st, err := os.Stat(path)
	if err != nil {
		return nil, fmt.Errorf("evacuation: %w", err)
	}
	if !st.Mode().IsRegular() || st.Size() > maxRulesBytes {
		return nil, errors.New("evacuation: rules path must be a regular file under 1 MiB")
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("evacuation: %w", err)
	}
	return Parse(data)
}

func bad(format string, args ...any) error {
	return fmt.Errorf("evacuation: invalid rules: "+format, args...)
}

// Validate checks every structural and numeric invariant the engine relies on.
func (r Rules) Validate() error {
	if blank(r.Version) {
		return bad("version is required")
	}
	if blank(r.Disclaimer) {
		return bad("disclaimer is required")
	}
	if err := r.validateGroundMotion(); err != nil {
		return err
	}
	if err := r.validateIntensity(); err != nil {
		return err
	}
	if err := r.validateSIG(); err != nil {
		return err
	}
	d := r.DepthClasses
	if !allFinite(d.ShallowBelowKM, d.DeepAboveKM) || d.ShallowBelowKM <= 0 || d.DeepAboveKM <= d.ShallowBelowKM {
		return bad("depth_classes need 0 < shallow_below_km < deep_above_km")
	}
	if err := r.validateLevels(); err != nil {
		return err
	}
	t := r.Tsunami
	if !allFinite(t.MinMagnitude, t.MaxDepthKM) || t.MinMagnitude <= 0 || t.MinMagnitude > 10 || t.MaxDepthKM <= 0 {
		return bad("tsunami_screening needs 0 < min_magnitude <= 10 and max_depth_km > 0")
	}
	if blank(t.AdviceCoastal) || blank(t.AdviceGeneral) || blank(t.UnknownOffshoreNote) {
		return bad("tsunami_screening advice texts are required")
	}
	for _, o := range t.OfficialLevels {
		if blank(o.Label) || blank(o.WaveHeight) || blank(o.PublicAction) {
			return bad("tsunami_screening.official_levels entries need label, wave_height and public_action")
		}
	}
	p := r.Policy
	if !allFinite(p.ShakingWindowSeconds, p.DefaultLookbackHours, p.DefaultRadiusKM, p.DefaultMinMagnitude) ||
		p.ShakingWindowSeconds <= 0 || p.ShakingWindowSeconds > 3600 ||
		p.DefaultLookbackHours <= 0 || p.DefaultLookbackHours > 366*24 ||
		p.DefaultRadiusKM <= 0 || p.DefaultRadiusKM > maxRadiusKM ||
		p.DefaultMinMagnitude < -3 || p.DefaultMinMagnitude > 10 {
		return bad("policy values are out of range")
	}
	return nil
}

func (r Rules) validateGroundMotion() error {
	g := r.GroundMotion
	if g.Model != modelGroundMotion {
		return bad("ground_motion.model must be %q", modelGroundMotion)
	}
	if !allFinite(g.C1, g.C2, g.C3, g.C4, g.C5) || g.C2 <= 0 {
		return bad("ground_motion coefficients must be finite and c2 > 0")
	}
	v := g.Validity
	if !allFinite(v.MinMagnitude, v.MaxMagnitude, v.MaxDistanceKM) ||
		v.MinMagnitude <= 0 || v.MaxMagnitude <= v.MinMagnitude || v.MaxMagnitude > 10 || v.MaxDistanceKM <= 0 {
		return bad("ground_motion.validity needs 0 < min_magnitude < max_magnitude <= 10 and max_distance_km > 0")
	}
	if g.FiniteSource.Enabled && !allFinite(g.FiniteSource.A, g.FiniteSource.B) {
		return bad("ground_motion.finite_source coefficients must be finite")
	}
	return nil
}

func (r Rules) validateIntensity() error {
	i := r.Intensity
	if i.Model != modelIntensity {
		return bad("intensity.model must be %q", modelIntensity)
	}
	if !allFinite(i.Low.C1, i.Low.C2, i.Low.T1, i.Mid.C1, i.Mid.C2, i.Mid.T1, i.High.C3, i.High.C4, i.MinMMI, i.MaxMMI) ||
		i.Low.T1 >= i.Mid.T1 || i.MinMMI >= i.MaxMMI || i.Low.C2 <= 0 || i.Mid.C2 <= 0 || i.High.C4 <= 0 {
		return bad("intensity segments must be finite, increasing and have positive slopes")
	}
	return nil
}

func (r Rules) validateSIG() error {
	cs := r.SIGScale.Classes
	if len(cs) == 0 {
		return bad("sig_scale.classes is required")
	}
	for i, c := range cs {
		if c.SIG != i+1 {
			return bad("sig_scale.classes must be numbered 1..n in order")
		}
		if blank(c.Name) || blank(c.Color) || blank(c.MMI) || blank(c.Impact) {
			return bad("sig_scale class %d needs name, color, mmi and impact", c.SIG)
		}
		if !finite(c.PGAGalMin) || c.PGAGalMin < 0 {
			return bad("sig_scale class %d has an invalid pga_gal_min", c.SIG)
		}
		if i == 0 && c.PGAGalMin != 0 {
			return bad("sig_scale class 1 must start at pga_gal_min 0")
		}
		if i > 0 && c.PGAGalMin <= cs[i-1].PGAGalMin {
			return bad("sig_scale pga_gal_min must be strictly increasing")
		}
	}
	return nil
}

func (r Rules) validateLevels() error {
	ls := r.Levels.List
	if len(ls) == 0 {
		return bad("levels.list is required")
	}
	seen := map[string]bool{}
	for i, l := range ls {
		if l.ID != i {
			return bad("levels must be numbered 0..n-1 in order")
		}
		if !keyRe.MatchString(l.Key) || seen[l.Key] {
			return bad("level %d needs a unique lowercase key", l.ID)
		}
		seen[l.Key] = true
		if blank(l.Label) || blank(l.Headline) || !colorRe.MatchString(l.Color) || !colorRe.MatchString(l.TextColor) {
			return bad("level %d needs label, headline and #RRGGBB colors", l.ID)
		}
		if i == 0 && l.MinSIG != 1 {
			return bad("level 0 must start at min_sig 1 so every SIG class maps to a level")
		}
		if i > 0 && l.MinSIG <= ls[i-1].MinSIG {
			return bad("level min_sig must be strictly increasing")
		}
		if l.MinSIG > len(r.SIGScale.Classes) {
			return bad("level %d min_sig exceeds the SIG scale", l.ID)
		}
		for _, s := range append(append([]string{}, l.During...), l.After...) {
			if blank(s) {
				return bad("level %d has an empty instruction", l.ID)
			}
		}
	}
	return nil
}
