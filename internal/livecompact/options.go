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

	// Card previews are budgeted in tokens, not characters, so the card cost
	// stays comparable for ASCII and CJK originals.
	DefaultCardExcerptTokens = 500
	CardHeadTokens           = 300
	CardTailTokens           = 200
)

// Options is the fully resolved rule set for one evaluation.
type Options struct {
	Enabled          bool
	StartTokens      int  // start cutting once usage reaches this line
	PressureTokens   int  // above this line the current-task guard is released
	KeepRounds       int  // keep the last N tool rounds as-is
	ChunkMinTokens   int  // a result smaller than this is never cut
	MinSavingsTokens int  // minimum net saving for one cut
	MaxCuts          int  // maximum cuts per evaluation
	RequireBackup    bool // fail-closed: a failed backup rejects that cut
	HidePaths        bool // when recall is on, cards do not expose absolute paths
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

// DefaultOptions derives the window-dependent lines. A missing or unknown
// window still yields a usable rule set; Select rejects it with "below_start".
func DefaultOptions(window int) Options {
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
				// the start line: the current-task guard is effectively disabled
				// (released as soon as cutting starts) rather than silently
				// equalling the start line.
				pressure = start + 1
			}
		}
	}
	return Options{
		Enabled:          false,
		StartTokens:      start,
		PressureTokens:   pressure,
		KeepRounds:       DefaultKeepRounds,
		ChunkMinTokens:   DefaultChunkMinTokens,
		MinSavingsTokens: DefaultMinSavingsTokens,
		MaxCuts:          DefaultMaxCuts,
		RequireBackup:    true,
		HidePaths:        false,
	}
}
