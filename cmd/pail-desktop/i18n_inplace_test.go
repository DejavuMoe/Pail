package main

import "testing"

// TestLanguageSaysTheBrowserAgainInPlace: the table's titles, its rows' type
// and class, their check boxes' names and the commands of the toolbar and the
// selection bar follow the language without a row or a button being made anew.
func TestLanguageSaysTheBrowserAgainInPlace(t *testing.T) {
	h := newHarness(t, "light")
	a := h.a
	var files []string
	for _, e := range a.rowsSig.Peek() {
		if !e.Folder {
			files = append(files, e.Key)
		}
	}
	if len(files) < 2 {
		t.Fatalf("the listing has %d files, want two to choose", len(files))
	}
	a.selSet.Replace(files[0], files[1])
	h.settle()
	h.mustHave("Type", "Folder", "TXT file", "Standard", "Upload", "Download", "Clear selection")
	if _, ok := h.tt.AccessNamed("Select README.txt"); !ok {
		t.Fatal("no check box is named Select README.txt")
	}

	texts := a.vc.builds.rowText
	before := h.tt.Stats().Made
	a.setLanguage("zh-Hans")
	h.settle()
	made := h.tt.Stats().Made - before
	h.mustHave("类型", "文件夹", "TXT 文件", "标准", "上传", "下载")
	h.mustNotHave("TXT file", "Standard", "Download")
	if _, ok := h.tt.AccessNamed("选择 README.txt"); !ok {
		t.Fatal("no check box is named 选择 README.txt")
	}
	// The rows were not made again: only their texts in the language were
	// said again, once each.
	if got := a.vc.builds.rowText - texts; got == 0 || got > len(a.rowsSig.Peek()) {
		t.Fatalf("the switch formatted %d row texts, want 1..%d", got, len(a.rowsSig.Peek()))
	}
	if made > 31 {
		t.Fatalf("switching the language made %d nodes, want at most the inspector's 31", made)
	}
}
