// Package model holds the value types shared by the Repo Wiki ingest, analyzer,
// cards, store and MCP packages. Keeping them here avoids import cycles and
// gives the SQLite rows and the exported card JSON one canonical shape.
package model

// Card Schema field names mirror plan §5.1.
type File struct {
	Path      string `json:"path"`
	BlobHash  string `json:"blobHash"`
	Lang      string `json:"lang"`
	Kind      string `json:"kind"`
	Excluded  bool   `json:"excluded"`
	LineCount int    `json:"lineCount"`
}

type Unit struct {
	ID          string `json:"id"`
	Kind        string `json:"kind"`
	DisplayName string `json:"displayName"`
	Lang        string `json:"lang"`
	Engine      string `json:"engine"`
	Confidence  string `json:"confidence"`
	RootDir     string `json:"rootDir"`
	InputHash   string `json:"inputHash"`
}

type Symbol struct {
	ID        int64  `json:"id"`
	UnitID    string `json:"unitId"`
	FilePath  string `json:"filePath"`
	SymbolKey string `json:"symbolKey"`
	Name      string `json:"name"`
	Kind      string `json:"kind"`
	StartLine int    `json:"startLine"`
	EndLine   int    `json:"endLine"`
	Exported  bool   `json:"exported"`
	Doc       string `json:"doc"`
}

type Edge struct {
	SrcSymbol    int64   `json:"srcSymbol"`
	DstSymbol    int64   `json:"dstSymbol"`
	Type         string  `json:"type"`
	Origin       string  `json:"origin"`
	Confidence   float64 `json:"confidence"`
	EvidenceJSON string  `json:"evidenceJson"`
}

type Evidence struct {
	Path       string `json:"path"`
	SymbolKey  string `json:"symbolKey,omitempty"`
	StartLine  int    `json:"start_line"`
	EndLine    int    `json:"end_line"`
	Quote      string `json:"quote,omitempty"`
}

// Card is the persisted card. BodyJSON holds the full schema-shaped object so
// an LLM-generated card and a structural card share one reader.
type Card struct {
	ID           string     `json:"id"`
	UnitID       string     `json:"unitId,omitempty"`
	Type         string     `json:"type"`
	Title        string     `json:"title"`
	Summary      string     `json:"summary"`
	BodyJSON     string     `json:"bodyJson"`
	SearchText   string     `json:"searchText"`
	InputHash    string     `json:"inputHash"`
	PromptVer    string     `json:"promptVer"`
	Engine       string     `json:"engine"`
	Confidence   string     `json:"confidence"`
	UpdatedAt    string     `json:"updatedAt"`
	Evidence     []Evidence `json:"evidence"`
	Sources      []string   `json:"sources,omitempty"`
	// Overlay is a user-authored Markdown supplement merged by GetCard.
	// OverlayStale is true when the overlay's source_hash no longer matches the
	// current card input_hash (plan §6 overlay / needs_review).
	Overlay      string `json:"overlay,omitempty"`
	OverlayStale bool   `json:"overlayStale,omitempty"`
}

// CardBody is the plan §5.1 JSON object stored in cards.body_json.
type CardBody struct {
	ID               string     `json:"id"`
	Type             string     `json:"type"`
	Title            string     `json:"title"`
	Summary          string     `json:"summary"`
	Responsibilities []string   `json:"responsibilities,omitempty"`
	Entrypoints      []string   `json:"entrypoints,omitempty"`
	Dependencies     []string   `json:"dependencies,omitempty"`
	Constraints      []string   `json:"constraints,omitempty"`
	Engine           string     `json:"engine"`
	Confidence       string     `json:"confidence"`
	Sources          []string   `json:"sources,omitempty"`
	Evidence         []Evidence `json:"evidence"`
}

type Guide struct {
	Slug   string `json:"slug"`
	Title  string `json:"title"`
	BodyMD string `json:"bodyMd"`
}
