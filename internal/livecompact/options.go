// Package livecompact implements the rule set behind pi-live-compact's
// "turn_end local reduction" without porting any of the plugin's code.
//
// At the end of a tool turn the sidecar can replace older, finished, long tool
// results in the *model-facing* message list with deterministic cards. The host
// transcript and the UI keep the original output; the original text is first
// written to a content-addressed backup file so a card is never a lossy cut.
//
// The package is deliberately free of sidecar/runtime dependencies: it only
// knows agentcore messages, compaction's single token estimator and a
// caller-supplied backup function.
package livecompact

// Default rule values, mirroring pi-live-compact's plan constants.
const (
	DefaultKeepRounds       = 3
	DefaultChunkMinTokens   = 1000
	DefaultMinSavingsTokens = 200
	DefaultMaxCuts          = 8
	StartTokensCap          = 48000
	StartTokensFloor        = 1000
	PressureRatioNumer      = 85
	PressureRatioDenom      = 100
	PressureHeadroom        = 24576

	// TaskRetainTokens bounds the recent-round retention budget: KeepRounds is
	// honored only while the retained rounds fit this budget (the newest round
	// is always kept). This replaces the old whole-current-task guard, so a
	// long single task starts shedding old results instead of climbing to the
	// pressure line untouched.
	TaskRetainWindowDivisor = 20
	TaskRetainMinTokens     = 20000
	TaskRetainMaxTokens     = 48000

	// SafePromptTokens leaves room for the model's next response. The
	// pressure line is capped below this budget when possible.
	DefaultOutputReserveTokens = 16384
	DefaultSafetyMarginTokens  = 4096

	// Emergency mode protects only the newest round and lets selection continue
	// toward EmergencyTargetTokens, ignoring the normal MaxCuts budget.
	DefaultEmergencyMaxCuts = 64
	EmergencyTargetNumer    = 85
	EmergencyTargetDenom    = 100

	// Archive/card-floor controls. Full cards accumulate under the floor; once
	// their total tokens exceed CardFloorBudget they are converted to minimal
	// archived pointer cards at a safe boundary. FloorResetTokens triggers that
	// conversion during a long task.
	CardFloorWindowDivisor = 100
	CardFloorMinTokens     = 8000
	CardFloorMaxTokens     = 16000
	FloorResetRatioNumer   = 55
	FloorResetRatioDenom   = 100

	// Card previews are budgeted in tokens, not characters, so the card cost
	// stays comparable for ASCII and CJK originals.
	DefaultCardExcerptTokens = 500
	CardHeadTokens           = 300
	CardTailTokens           = 200
)

// Options is the fully resolved rule set for one evaluation.
type Options struct {
	Enabled               bool
	StartTokens           int  // start cutting once usage reaches this line
	PressureTokens        int  // above this line evaluation switches to emergency mode
	KeepRounds            int  // keep the last N tool rounds as-is, bounded by TaskRetainTokens
	TaskRetainTokens      int  // token budget for recent verbatim rounds
	ChunkMinTokens        int  // a result smaller than this is never cut
	MinSavingsTokens      int  // minimum net saving for one cut
	MaxCuts               int  // maximum cuts per normal evaluation
	EmergencyMaxCuts      int  // maximum cuts per emergency evaluation
	EmergencyTargetTokens int  // emergency pass stops once estimated usage reaches this
	CardFloorBudget       int  // active full-card token budget before archiving
	FloorResetTokens      int  // context usage that triggers mid-task card archiving
	RequireBackup         bool // fail-closed: a failed backup rejects that cut
	HidePaths             bool // when recall is on, cards do not expose absolute paths
}

// Usage is the context usage observed at evaluation time. Window is the
// provider's context window; Tokens comes from compaction.EstimateContextTokens.
type Usage struct {
	Tokens int
	Window int
}

// BackupStore persists the original tool-result text and returns the path of
// the backup. It is supplied by the sidecar so this package never touches the
// filesystem itself.
type BackupStore func(text string) (path string, err error)

// SafePromptTokens is the prompt budget left after reserving room for the next
// model response and a safety margin. maxOutputTokens <= 0 falls back to
// DefaultOutputReserveTokens.
func SafePromptTokens(window, maxOutputTokens int) int {
	if window <= 0 {
		return 0
	}
	reserve := DefaultOutputReserveTokens
	if maxOutputTokens > reserve {
		reserve = maxOutputTokens
	}
	return window - reserve - DefaultSafetyMarginTokens
}

func taskRetainTokens(window int) int {
	budget := window / TaskRetainWindowDivisor
	if budget < TaskRetainMinTokens {
		budget = TaskRetainMinTokens
	}
	if budget > TaskRetainMaxTokens {
		budget = TaskRetainMaxTokens
	}
	return budget
}

func cardFloorBudget(window int) int {
	budget := window / CardFloorWindowDivisor
	if budget < CardFloorMinTokens {
		budget = CardFloorMinTokens
	}
	if budget > CardFloorMaxTokens {
		budget = CardFloorMaxTokens
	}
	return budget
}

func floorResetTokens(window int) int {
	if window <= 0 {
		return 0
	}
	return window * FloorResetRatioNumer / FloorResetRatioDenom
}

func emergencyTarget(pressure, start int) int {
	if pressure <= 0 {
		return 0
	}
	target := pressure * EmergencyTargetNumer / EmergencyTargetDenom
	if target < start {
		target = start
	}
	if pressure > start && target >= pressure {
		target = pressure - 1
	}
	return target
}

// DefaultOptions derives the window-dependent lines. A missing or unknown
// window still yields a usable rule set; Select rejects it with "below_start".
func DefaultOptions(window int) Options {
	return DefaultOptionsWithOutput(window, 0)
}

// DefaultOptionsWithOutput derives the window-dependent lines while reserving
// maxOutputTokens for the next model response.
func DefaultOptionsWithOutput(window, maxOutputTokens int) Options {
	start := window / 4
	if start < StartTokensFloor {
		start = StartTokensFloor
	}
	if start > StartTokensCap {
		start = StartTokensCap
	}
	pressure := 0
	if window > 0 {
		// min(floor(window*0.85), max(StartTokens+1, window-24576)), clamped so
		// the pressure line is always strictly above the start line.
		eightyFive := window * PressureRatioNumer / PressureRatioDenom
		headroom := window - PressureHeadroom
		upper := start + 1
		if headroom > upper {
			upper = headroom
		}
		pressure = eightyFive
		if upper < pressure {
			pressure = upper
		}
		if pressure <= start {
			if eightyFive > start {
				// Clamp between the start line and the 85% line.
				pressure = start + (eightyFive-start)/2
				if pressure <= start {
					pressure = start + 1
				}
			} else {
				// The window is so small that even the 85% line is at or below
				// the start line: the pressure line sits one token above start
				// rather than silently equalling it.
				pressure = start + 1
			}
		}
		// Reserve room for the next model response before the request would
		// overrun the provider's window. Only tighten when that still leaves a
		// meaningful band above StartTokens.
		if safe := SafePromptTokens(window, maxOutputTokens); safe > start && safe < pressure {
			pressure = safe
		}
	}
	return Options{
		Enabled:               false,
		StartTokens:           start,
		PressureTokens:        pressure,
		KeepRounds:            DefaultKeepRounds,
		TaskRetainTokens:      taskRetainTokens(window),
		ChunkMinTokens:        DefaultChunkMinTokens,
		MinSavingsTokens:      DefaultMinSavingsTokens,
		MaxCuts:               DefaultMaxCuts,
		EmergencyMaxCuts:      DefaultEmergencyMaxCuts,
		EmergencyTargetTokens: emergencyTarget(pressure, start),
		CardFloorBudget:       cardFloorBudget(window),
		FloorResetTokens:      floorResetTokens(window),
		RequireBackup:         true,
		HidePaths:             false,
	}
}
