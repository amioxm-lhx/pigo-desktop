// Package ingest walks a repository read-only, hashes every tracked-looking
// file, identifies its language, and groups files into deterministic units.
// It never writes into the working tree (plan §4.1, §5 stage 1-2).
package ingest

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/smallnest/pigo/internal/repowiki/model"
	"github.com/smallnest/pigo/internal/repowiki/textutil"
)

// excludedDirs are never traversed. This is deliberately conservative: a
// vendored tree would otherwise dwarf the repository's own units.
var excludedDirs = map[string]bool{
	".git": true, ".hg": true, ".svn": true, "node_modules": true,
	"vendor": true, "target": true, "dist": true, "build": true,
	".idea": true, ".vscode": true, ".next": true, "coverage": true,
	"__pycache__": true, ".cache": true, "bin": true, "obj": true,
}

var langByExt = map[string]string{
	".go": "go", ".ts": "typescript", ".tsx": "typescript",
	".js": "javascript", ".jsx": "javascript", ".mjs": "javascript",
	".java": "java", ".kt": "kotlin", ".py": "python",
	".rs": "rust", ".c": "c", ".h": "c", ".cc": "cpp", ".cpp": "cpp",
	".vue": "vue", ".cs": "csharp", ".rb": "ruby", ".php": "php",
	".md": "markdown", ".markdown": "markdown",
	".json": "json", ".yaml": "yaml", ".yml": "yaml", ".toml": "toml",
	".sql": "sql", ".html": "html", ".css": "css", ".sh": "shell",
}

// binaryExt lists extensions that are never human-readable source. They are
// rejected before the file is read so binary assets never enter the index or
// become evidence candidates. Ambiguous names (.dat, .bin, .db, .svg, ...)
// are intentionally left out and decided by the content sniff below.
var binaryExt = map[string]bool{
	// images
	".gif": true, ".png": true, ".jpg": true, ".jpeg": true, ".bmp": true,
	".ico": true, ".webp": true, ".tif": true, ".tiff": true, ".psd": true,
	".svgz": true, ".heic": true,
	// fonts
	".woff": true, ".woff2": true, ".ttf": true, ".otf": true, ".eot": true,
	// audio / video
	".mp3": true, ".mp4": true, ".avi": true, ".mov": true, ".wav": true,
	".flv": true, ".wmv": true, ".ogg": true, ".m4a": true, ".webm": true,
	// archives / compiled artifacts / executables
	".zip": true, ".rar": true, ".7z": true, ".gz": true, ".tar": true,
	".bz2": true, ".xz": true, ".jar": true, ".war": true, ".ear": true,
	".class": true, ".pyc": true, ".pyo": true, ".pyd": true, ".so": true,
	".dll": true, ".exe": true, ".lib": true, ".obj": true, ".o": true,
	".a": true, ".dylib": true, ".pdb": true,
	// office documents
	".pdf": true, ".doc": true, ".docx": true, ".xls": true, ".xlsx": true,
	".ppt": true, ".pptx": true,
}

// MaxFileBytes skips generated blobs / binaries that would only add noise.
const MaxFileBytes = 2 << 20

// Scan returns the file inventory plus treeHash = sha256 of sorted
// "path\tblobHash\n" lines. treeHash is the incremental-build input.
func Scan(root string) ([]model.File, string, error) {
	var files []model.File
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil // unreadable directory: skip, don't fail the build
		}
		if d.IsDir() {
			if path != root && excludedDirs[strings.ToLower(d.Name())] {
				return filepath.SkipDir
			}
			return nil
		}
		if !d.Type().IsRegular() {
			return nil
		}
		info, err := d.Info()
		if err != nil || info.Size() > MaxFileBytes {
			return nil
		}
		rel, err := filepath.Rel(root, path)
		if err != nil {
			return nil
		}
		rel = filepath.ToSlash(rel)
		if strings.HasPrefix(rel, ".") && !strings.Contains(rel, "/") {
			// top-level dotfiles still matter (go.mod etc.); only skip hidden dirs
		}
		lang, kind := classify(rel, info.Size())
		if kind == "binary" {
			return nil
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return nil
		}
		// Content sniff catches binaries with an unknown/ambiguous extension
		// (or a misleading one). Without this, a GIF would be classified as
		// "doc" and later quoted as evidence, failing the whole build.
		if textutil.IsBinary(data) {
			return nil
		}
		sum := sha256.Sum256(data)
		lineCount := 0
		if kind == "source" || kind == "config" || kind == "doc" {
			lineCount = strings.Count(string(data), "\n") + 1
		}
		files = append(files, model.File{
			Path: rel, BlobHash: hex.EncodeToString(sum[:]),
			Lang: lang, Kind: kind, LineCount: lineCount,
		})
		return nil
	})
	if err != nil {
		return nil, "", fmt.Errorf("repowiki: scan %s: %w", root, err)
	}
	sort.Slice(files, func(i, j int) bool { return files[i].Path < files[j].Path })
	h := sha256.New()
	for _, f := range files {
		fmt.Fprintf(h, "%s\t%s\n", f.Path, f.BlobHash)
	}
	return files, hex.EncodeToString(h.Sum(nil)), nil
}

func classify(rel string, size int64) (lang, kind string) {
	ext := strings.ToLower(filepath.Ext(rel))
	if binaryExt[ext] {
		return "other", "binary"
	}
	lang = langByExt[ext]
	if lang == "" {
		lang = "other"
	}
	base := strings.ToLower(filepath.Base(rel))
	switch {
	case strings.HasSuffix(base, ".min.js") || strings.HasSuffix(base, ".map") ||
		strings.HasSuffix(base, ".lock") || ext == ".sum" || ext == ".mod":
		if ext == ".mod" || ext == ".sum" {
			return "go", "config"
		}
		return lang, "generated"
	case ext == ".md" || ext == ".markdown" || ext == ".txt" || ext == ".rst":
		return lang, "doc"
	case strings.Contains(base, "_test.") || strings.HasPrefix(base, "test_") ||
		strings.Contains(rel, "/test/") || strings.Contains(rel, "/tests/"):
		return lang, "test"
	case lang == "other":
		return lang, "doc"
	case lang == "json" || lang == "yaml" || lang == "toml" || lang == "sql" ||
		lang == "html" || lang == "css" || lang == "shell":
		return lang, "config"
	default:
		return lang, "source"
	}
}

// Units groups by directory for the P0 go/ast degraded mode (plan §3.4:
// "Go 降级 | 目录"). Every directory containing source files becomes one unit.
// P1's exact mode replaces this with go list ImportPath-based packages.
func Units(files []model.File) ([]model.Unit, error) {
	byDir := map[string][]model.File{}
	for _, f := range files {
		if f.Kind != "source" && f.Kind != "config" && f.Kind != "doc" {
			continue
		}
		dir := pathDir(f.Path)
		byDir[dir] = append(byDir[dir], f)
	}
	dirs := make([]string, 0, len(byDir))
	for d := range byDir {
		dirs = append(dirs, d)
	}
	sort.Strings(dirs)

	out := make([]model.Unit, 0, len(dirs))
	for _, d := range dirs {
		h := sha256.New()
		for _, f := range byDir[d] {
			fmt.Fprintf(h, "%s\t%s\n", f.Path, f.BlobHash)
		}
		name := d
		if name == "." {
			name = "(root)"
		}
		lang := dominantLang(byDir[d])
		out = append(out, model.Unit{
			ID: "dir:" + d, Kind: "directory", DisplayName: name,
			Lang: lang, Engine: engineForLang(lang), Confidence: "overview",
			RootDir: d, InputHash: hex.EncodeToString(h.Sum(nil)),
		})
	}
	return out, nil
}

// engineForLang labels provenance honestly: Go facts come from go/ast, other
// languages from the degraded regex analyzers, and mixed/no-source dirs from
// the filesystem walk only.
func engineForLang(lang string) string {
	switch lang {
	case "go":
		return "go-ast-1"
	case "", "other":
		return "dir-1"
	default:
		return "regex-1"
	}
}

func dominantLang(files []model.File) string {
	count := map[string]int{}
	for _, f := range files {
		if f.Kind == "source" {
			count[f.Lang]++
		}
	}
	best, n := "other", 0
	for l, c := range count {
		if c > n {
			best, n = l, c
		}
	}
	return best
}

func pathDir(p string) string {
	i := strings.LastIndex(p, "/")
	if i < 0 {
		return "."
	}
	return p[:i]
}
