package evacuation

import (
	"errors"
	"fmt"
	"math"
	"sort"
	"strconv"
	"strings"
	"time"
)

// Phase says which part of the guidance applies right now.
const (
	PhaseDuring = "during" // the event is recent enough that shaking may still be going on
	PhaseAfter  = "after"  // shaking has ended; post-earthquake guidance
	PhaseNone   = "none"   // nothing to act on
)

// Depth classes, named as BMKG does.
const (
	DepthShallow      = "dangkal"
	DepthIntermediate = "menengah"
	DepthDeep         = "dalam"
)

const earthRadiusKM = 6371.0088

// Event is the earthquake input. Offshore is nil when the data cannot say
// whether the epicentre is at sea.
type Event struct {
	ID        string
	Magnitude float64
	DepthKM   float64
	Lat, Lon  float64
	Time      time.Time
	Offshore  *bool
}

// Site is where the person is. Coastal is nil when unknown.
type Site struct {
	Lat, Lon float64
	Coastal  *bool
}

// LevelRef is an alert level as exposed by the API.
type LevelRef struct {
	ID        int    `json:"id"`
	Key       string `json:"key"`
	Label     string `json:"label"`
	Color     string `json:"color"`
	TextColor string `json:"text_color"`
}

// SIGRef is a SIG-BMKG class as exposed by the API.
type SIGRef struct {
	Scale  int    `json:"scale"`
	Name   string `json:"name"`
	Color  string `json:"color"`
	MMI    string `json:"mmi"`
	Impact string `json:"impact"`
}

// TsunamiScreen is the per-event tsunami potential screening.
type TsunamiScreen struct {
	Potential     bool `json:"potential"`
	OffshoreKnown bool `json:"offshore_known"`
}

// Assessment is the engine's verdict for one earthquake at one site. The
// numeric estimate fields are null when the event was not evaluated.
type Assessment struct {
	EventID       string        `json:"event_id"`
	Evaluated     bool          `json:"evaluated"`
	Reason        string        `json:"reason,omitempty"`
	EpicentralKM  float64       `json:"epicentral_km"`
	HypocentralKM float64       `json:"hypocentral_km"`
	RuptureKM     *float64      `json:"rupture_distance_km"`
	PGAGal        *float64      `json:"pga_gal"`
	MMI           *float64      `json:"mmi"`
	SIG           *SIGRef       `json:"sig"`
	Level         *LevelRef     `json:"level"`
	DepthClass    string        `json:"depth_class"`
	Phase         string        `json:"phase"`
	Tsunami       TsunamiScreen `json:"tsunami"`
	Notes         []string      `json:"notes"`
}

// TsunamiAdvice is the tsunami guidance attached to a Summary.
type TsunamiAdvice struct {
	EventID        string                 `json:"event_id"`
	Advice         string                 `json:"advice"`
	OfficialLevels []OfficialTsunamiLevel `json:"official_levels"`
	Basis          string                 `json:"basis"`
}

// Counts summarises how many events were seen and assessed.
type Counts struct {
	Events       int `json:"events"`
	Evaluated    int `json:"evaluated"`
	NotEvaluated int `json:"not_evaluated"`
}

// ModelRef names the models behind an estimate.
type ModelRef struct {
	GroundMotion string `json:"ground_motion"`
	Intensity    string `json:"intensity"`
	Scale        string `json:"scale"`
}

// Summary is the overall verdict for a site.
type Summary struct {
	RulesVersion   string         `json:"rules_version"`
	Level          LevelRef       `json:"level"`
	Headline       string         `json:"headline"`
	Phase          string         `json:"phase"`
	Instructions   []string       `json:"instructions"`
	TriggerEventID *string        `json:"trigger_event_id"`
	Tsunami        *TsunamiAdvice `json:"tsunami"`
	Counts         Counts         `json:"counts"`
	Model          ModelRef       `json:"model"`
	Disclaimer     string         `json:"disclaimer"`
}

// Engine evaluates earthquakes against a validated rule set. It is
// immutable after construction and safe for concurrent use.
type Engine struct {
	rules Rules
}

// Rules returns a copy of the rule set. Slices are shared; callers must not
// modify them.
func (e *Engine) Rules() Rules { return e.rules }

// Policy returns the application defaults.
func (e *Engine) Policy() Policy { return e.rules.Policy }

// Version identifies the rule set in use.
func (e *Engine) Version() string { return e.rules.Version }

// PGAGal is the Fukushima & Tanaka (1990) peak ground acceleration in cm/s2
// (gal) for magnitude m at distance rKM from the rupture.
func (e *Engine) PGAGal(m, rKM float64) float64 {
	g := e.rules.GroundMotion
	logA := g.C1*m - math.Log10(rKM+g.C2*math.Pow(10, g.C3*m)) - g.C4*rKM + g.C5
	return math.Pow(10, logA)
}

// MMI converts a PGA in gal to Modified Mercalli Intensity (Worden et al.
// 2012), clamped to the configured range.
func (e *Engine) MMI(pgaGal float64) float64 {
	i := e.rules.Intensity
	if pgaGal <= 0 {
		return i.MinMMI
	}
	l := math.Log10(pgaGal)
	var mmi float64
	switch {
	case l < i.Low.T1:
		mmi = i.Low.C1 + i.Low.C2*l
	case l < i.Mid.T1:
		mmi = i.Mid.C1 + i.Mid.C2*l
	default:
		mmi = i.High.C3 + i.High.C4*l
	}
	return math.Min(i.MaxMMI, math.Max(i.MinMMI, mmi))
}

// RuptureLengthKM is the Wells & Coppersmith (1994) subsurface rupture length.
func (e *Engine) RuptureLengthKM(m float64) float64 {
	f := e.rules.GroundMotion.FiniteSource
	return math.Pow(10, f.A+f.B*m)
}

// sigFor returns the SIG-BMKG class containing pgaGal.
func (e *Engine) sigFor(pgaGal float64) SIGClass {
	cs := e.rules.SIGScale.Classes
	for i := len(cs) - 1; i > 0; i-- {
		if pgaGal >= cs[i].PGAGalMin {
			return cs[i]
		}
	}
	return cs[0]
}

// levelFor returns the alert level for a SIG class.
func (e *Engine) levelFor(sig int) LevelRule {
	ls := e.rules.Levels.List
	for i := len(ls) - 1; i > 0; i-- {
		if sig >= ls[i].MinSIG {
			return ls[i]
		}
	}
	return ls[0]
}

func levelRef(l LevelRule) LevelRef {
	return LevelRef{ID: l.ID, Key: l.Key, Label: l.Label, Color: l.Color, TextColor: l.TextColor}
}

// DepthClass names a depth with the BMKG classes.
func (e *Engine) DepthClass(depthKM float64) string {
	d := e.rules.DepthClasses
	switch {
	case depthKM < d.ShallowBelowKM:
		return DepthShallow
	case depthKM > d.DeepAboveKM:
		return DepthDeep
	default:
		return DepthIntermediate
	}
}

// TsunamiPotential applies the InaTEWS screening. When offshore is nil the
// result is a conservative "potential" with OffshoreKnown false.
func (e *Engine) TsunamiPotential(m, depthKM float64, offshore *bool) TsunamiScreen {
	t := e.rules.Tsunami
	if m < t.MinMagnitude || depthKM > t.MaxDepthKM {
		return TsunamiScreen{OffshoreKnown: offshore != nil}
	}
	if offshore != nil && !*offshore {
		return TsunamiScreen{OffshoreKnown: true}
	}
	return TsunamiScreen{Potential: true, OffshoreKnown: offshore != nil}
}

func rad(d float64) float64 { return d * math.Pi / 180 }

// HaversineKM is the great-circle distance between two points.
func HaversineKM(lat1, lon1, lat2, lon2 float64) float64 {
	p1, p2 := rad(lat1), rad(lat2)
	dp, dl := rad(lat2-lat1), rad(lon2-lon1)
	a := math.Sin(dp/2)*math.Sin(dp/2) + math.Cos(p1)*math.Cos(p2)*math.Sin(dl/2)*math.Sin(dl/2)
	return 2 * earthRadiusKM * math.Asin(math.Min(1, math.Sqrt(a)))
}

func round1(v float64) float64 { return math.Round(v*10) / 10 }

// idf formats a number with an Indonesian decimal comma.
func idf(v float64, prec int) string {
	return strings.Replace(strconv.FormatFloat(v, 'f', prec, 64), ".", ",", 1)
}

func validLatLon(lat, lon float64) bool {
	return finite(lat) && finite(lon) && lat >= -90 && lat <= 90 && lon >= -180 && lon <= 180
}

// Assess evaluates one earthquake at one site at time now.
func (e *Engine) Assess(ev Event, site Site, now time.Time) Assessment {
	a := Assessment{EventID: ev.ID, Notes: []string{}}
	if !finite(ev.Magnitude) || !finite(ev.DepthKM) || ev.DepthKM < 0 || !validLatLon(ev.Lat, ev.Lon) {
		a.Phase = PhaseNone
		a.Reason = "Data gempa tidak valid."
		return a
	}
	epi := HaversineKM(site.Lat, site.Lon, ev.Lat, ev.Lon)
	hypo := math.Hypot(epi, ev.DepthKM)
	a.EpicentralKM, a.HypocentralKM = round1(epi), round1(hypo)
	a.DepthClass = e.DepthClass(ev.DepthKM)
	a.Tsunami = e.TsunamiPotential(ev.Magnitude, ev.DepthKM, ev.Offshore)
	a.Phase = PhaseAfter
	if age := now.Sub(ev.Time); age <= time.Duration(e.rules.Policy.ShakingWindowSeconds*float64(time.Second)) {
		a.Phase = PhaseDuring
	}

	gm := e.rules.GroundMotion
	if ev.Magnitude < gm.Validity.MinMagnitude {
		a.Reason = fmt.Sprintf("Magnitudo %s di bawah rentang validitas model (M ≥ %s): guncangan tidak diperkirakan.",
			idf(ev.Magnitude, 1), idf(gm.Validity.MinMagnitude, 1))
		return a
	}

	r := hypo
	if gm.FiniteSource.Enabled {
		r = math.Max(hypo-e.RuptureLengthKM(ev.Magnitude)/2, 0)
	}
	pga := e.PGAGal(ev.Magnitude, r)
	if !finite(pga) {
		a.Reason = "Perhitungan guncangan gagal."
		return a
	}
	sig := e.sigFor(pga)
	lvl := levelRef(e.levelFor(sig.SIG))
	mmi := round1(e.MMI(pga))
	rr, pp := round1(r), round1(pga)

	a.Evaluated = true
	a.RuptureKM, a.PGAGal, a.MMI = &rr, &pp, &mmi
	a.SIG = &SIGRef{Scale: sig.SIG, Name: sig.Name, Color: sig.Color, MMI: sig.MMI, Impact: sig.Impact}
	a.Level = &lvl

	if ev.Magnitude > gm.Validity.MaxMagnitude {
		a.Notes = append(a.Notes, fmt.Sprintf("Magnitudo %s di atas rentang validitas model (M ≤ %s): hasil ekstrapolasi.",
			idf(ev.Magnitude, 1), idf(gm.Validity.MaxMagnitude, 2)))
	}
	if epi > gm.Validity.MaxDistanceKM {
		a.Notes = append(a.Notes, fmt.Sprintf("Jarak %s km di luar rentang validitas model (≤ %s km): hasil ekstrapolasi.",
			idf(epi, 0), idf(gm.Validity.MaxDistanceKM, 0)))
	}
	if a.DepthClass != DepthShallow {
		a.Notes = append(a.Notes, fmt.Sprintf("Gempa berkedalaman %s: persamaan dikembangkan dari gempa dangkal, sehingga perkiraan guncangan kurang andal.", a.DepthClass))
	}
	return a
}

// Evaluate assesses every event for a site and derives the overall verdict.
// The returned assessments are ordered most serious first: evaluated events
// before the rest, then by alert level, PGA, recency and ID.
func (e *Engine) Evaluate(events []Event, site Site, now time.Time) (Summary, []Assessment, error) {
	if !validLatLon(site.Lat, site.Lon) {
		return Summary{}, nil, errors.New("evacuation: invalid site coordinates")
	}
	byID := make(map[string]Event, len(events))
	as := make([]Assessment, 0, len(events))
	for _, ev := range events {
		byID[ev.ID] = ev
		as = append(as, e.Assess(ev, site, now))
	}
	sort.SliceStable(as, func(i, j int) bool {
		x, y := as[i], as[j]
		if x.Evaluated != y.Evaluated {
			return x.Evaluated
		}
		if x.Evaluated {
			if x.Level.ID != y.Level.ID {
				return x.Level.ID > y.Level.ID
			}
			if *x.PGAGal != *y.PGAGal {
				return *x.PGAGal > *y.PGAGal
			}
		}
		if tx, ty := byID[x.EventID].Time, byID[y.EventID].Time; !tx.Equal(ty) {
			return tx.After(ty)
		}
		return x.EventID < y.EventID
	})

	counts := Counts{Events: len(as)}
	for _, a := range as {
		if a.Evaluated {
			counts.Evaluated++
		}
	}
	counts.NotEvaluated = counts.Events - counts.Evaluated

	rules := e.rules
	s := Summary{
		RulesVersion: rules.Version,
		Phase:        PhaseNone,
		Counts:       counts,
		Disclaimer:   rules.Disclaimer,
		Model: ModelRef{
			GroundMotion: rules.GroundMotion.Model,
			Intensity:    rules.Intensity.Model,
			Scale:        "SIG-BMKG",
		},
	}
	lvl := rules.Levels.List[0]
	if len(as) > 0 && as[0].Evaluated {
		lvl = rules.Levels.List[as[0].Level.ID]
		id := as[0].EventID
		s.TriggerEventID = &id
		s.Phase = as[0].Phase
	}
	s.Level = levelRef(lvl)
	s.Headline = lvl.Headline
	s.Instructions = []string{}
	if s.Phase == PhaseDuring {
		s.Instructions = append(s.Instructions, lvl.During...)
	}
	s.Instructions = append(s.Instructions, lvl.After...)
	s.Tsunami = e.tsunamiAdvice(events, site)
	return s, as, nil
}

// tsunamiAdvice picks the most significant event that passes the screening
// (largest magnitude, then nearest) and builds guidance for the site.
func (e *Engine) tsunamiAdvice(events []Event, site Site) *TsunamiAdvice {
	var best *Event
	var bestDist float64
	for i := range events {
		ev := events[i]
		if !finite(ev.Magnitude) || !finite(ev.DepthKM) || !validLatLon(ev.Lat, ev.Lon) {
			continue
		}
		if !e.TsunamiPotential(ev.Magnitude, ev.DepthKM, ev.Offshore).Potential {
			continue
		}
		d := HaversineKM(site.Lat, site.Lon, ev.Lat, ev.Lon)
		if best == nil || ev.Magnitude > best.Magnitude || (ev.Magnitude == best.Magnitude && d < bestDist) {
			best, bestDist = &events[i], d
		}
	}
	if best == nil {
		return nil
	}
	t := e.rules.Tsunami
	advice := t.AdviceGeneral
	if site.Coastal != nil && *site.Coastal {
		advice = t.AdviceCoastal
	}
	if best.Offshore == nil {
		advice += " " + t.UnknownOffshoreNote
	}
	return &TsunamiAdvice{EventID: best.ID, Advice: advice, OfficialLevels: t.OfficialLevels, Basis: t.Basis}
}
