package ingest

import (
	"os"
	"path/filepath"
	"testing"
)

func TestScanSkipsBinaryAssetsButKeepsCJKText(t *testing.T) {
	root := t.TempDir()
	mustWrite := func(rel string, data []byte) {
		t.Helper()
		p := filepath.Join(root, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, data, 0o644); err != nil {
			t.Fatal(err)
		}
	}

	const assetDir = "web/static/UE/dialogs/attachment/fileTypeImages/"

	// Real GIF header + NUL-heavy palette, mirroring UEditor fileTypeImages.
	gif := append([]byte{'G', 'I', 'F', '8', '9', 'a', 0x10, 0x00}, make([]byte, 256)...)
	mustWrite(assetDir+"icon_chm.gif", gif)
	mustWrite(assetDir+"icon_default.png", []byte{0x89, 'P', 'N', 'G', 0x0d, 0x0a, 0x1a, 0x0a, 0, 0, 0, 1, 2, 3})
	// Unknown extension: the extension blacklist cannot help, the content
	// sniff must reject it.
	mustWrite("assets/logo.blob", []byte{0x00, 0x01, 0x02, 0x00, 0xff, 0xfe})

	// GBK-encoded CJK on a very long single line: not valid UTF-8, but text.
	gbk := []byte("// ")
	for i := 0; i < 200; i++ {
		gbk = append(gbk, 0xD6, 0xD0) // "中" in GBK
	}
	gbk = append(gbk, '\n')
	mustWrite("src/GbkNote.java", gbk)
	mustWrite("src/Main.java", []byte("package src;\npublic class Main {}\n"))
	mustWrite("README.md", []byte("# demo\n"))

	files, _, err := Scan(root)
	if err != nil {
		t.Fatal(err)
	}
	seen := map[string]bool{}
	for _, f := range files {
		seen[f.Path] = true
	}
	for _, bad := range []string{
		assetDir + "icon_chm.gif", assetDir + "icon_default.png", "assets/logo.blob",
	} {
		if seen[bad] {
			t.Errorf("binary asset %q entered the index", bad)
		}
	}
	for _, good := range []string{"src/GbkNote.java", "src/Main.java", "README.md"} {
		if !seen[good] {
			t.Errorf("text file %q was dropped", good)
		}
	}

	units, err := Units(files)
	if err != nil {
		t.Fatal(err)
	}
	foundSrc := false
	for _, u := range units {
		if u.RootDir == "web/static/UE/dialogs/attachment/fileTypeImages" {
			t.Fatalf("pure asset directory produced a unit: %s", u.ID)
		}
		if u.RootDir == "src" {
			foundSrc = true
		}
	}
	if !foundSrc {
		t.Fatal("src directory lost its unit")
	}
}
