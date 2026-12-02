package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"golang.org/x/text/encoding/simplifiedchinese"
)

func TestParseAnkiStandardExport(t *testing.T) {
	input := "\xEF\xBB\xBF" + strings.Join([]string{
		"#separator:tab",
		"#html:true",
		"#columns:Word\tPhonetic\tMeaning\tExample\tTags",
		"#tags column:5",
		"abandon\t/əˈbændən/\t<div>v. 放弃；抛弃</div>[sound:abandon.mp3]\t\"Line 1<br>Line 2 &amp; &quot;quote&quot;\"\tcet4 highfreq",
		"ability\t/əˈbɪləti/\tn. 能力\tShe has the ability.\tcet4",
	}, "\r\n")

	deck, err := parseAnkiText("CET4", "CET4.txt", []byte(input))
	if err != nil {
		t.Fatalf("parse failed: %v", err)
	}
	if len(deck.Cards) != 2 {
		t.Fatalf("expected 2 cards, got %d", len(deck.Cards))
	}
	if deck.MaxCols != 4 {
		t.Fatalf("expected 4 content columns (tags excluded), got %d", deck.MaxCols)
	}
	if len(deck.Columns) != 4 || deck.Columns[0] != "Word" || deck.Columns[3] != "Example" {
		t.Fatalf("unexpected columns: %#v", deck.Columns)
	}
	c0 := deck.Cards[0]
	if c0.Fields[0] != "abandon" {
		t.Fatalf("unexpected field 0: %q", c0.Fields[0])
	}
	if c0.Fields[2] != "v. 放弃；抛弃" {
		t.Fatalf("expected cleaned meaning, got %q", c0.Fields[2])
	}
	if c0.Fields[3] != "Line 1\nLine 2 & \"quote\"" {
		t.Fatalf("expected multiline HTML cleaned example, got %q", c0.Fields[3])
	}
	if c0.Tags != "cet4 highfreq" {
		t.Fatalf("unexpected tags: %q", c0.Tags)
	}
}

func TestParseAnkiMultilineQuotedAndDuplicates(t *testing.T) {
	input := strings.Join([]string{
		"#separator:tab",
		"#html:false",
		"apple\t\"n. 苹果\n例句: An \"\"apple\"\" a day.\"",
		"apple\tn. 苹果公司",
	}, "\n")

	deck, err := parseAnkiText("Demo", "Demo.tsv", []byte(input))
	if err != nil {
		t.Fatalf("parse failed: %v", err)
	}
	if len(deck.Cards) != 2 {
		t.Fatalf("expected 2 cards, got %d", len(deck.Cards))
	}
	if deck.Cards[0].ID == deck.Cards[1].ID {
		t.Fatalf("duplicate front text must get distinct stable IDs: %q", deck.Cards[0].ID)
	}
	if !strings.Contains(deck.Cards[0].Fields[1], `An "apple" a day.`) {
		t.Fatalf("escaped quote mismatch: %q", deck.Cards[0].Fields[1])
	}
}

func TestParseAnkiGUIDAndReexportStability(t *testing.T) {
	v1 := "#separator:tab\n#guid column:1\n#notetype column:2\n#deck column:3\ng1\tBasic\tDeckA\thello\t你好\n"
	v2 := "#separator:tab\n#guid column:1\n#notetype column:2\n#deck column:3\ng1\tBasic\tDeckA\thello!\t你好（更新）\ng2\tBasic\tDeckA\tworld\t世界\n"

	d1, err := parseAnkiText("A", "a.txt", []byte(v1))
	if err != nil {
		t.Fatal(err)
	}
	d2, err := parseAnkiText("A", "a.txt", []byte(v2))
	if err != nil {
		t.Fatal(err)
	}
	if d1.Cards[0].ID != d2.Cards[0].ID {
		t.Fatalf("GUID-based card ID changed across re-export: %q vs %q", d1.Cards[0].ID, d2.Cards[0].ID)
	}
	if len(d1.Cards[0].Fields) != 2 || d1.Cards[0].Fields[0] != "hello" || d1.Cards[0].Fields[1] != "你好" {
		t.Fatalf("metadata columns should be excluded: %#v", d1.Cards[0].Fields)
	}
}

func TestParseAnkiGB18030AndCSV(t *testing.T) {
	utf8Text := "cat,猫\ndog,狗\n"
	gbBytes, err := simplifiedchinese.GB18030.NewEncoder().Bytes([]byte(utf8Text))
	if err != nil {
		t.Fatal(err)
	}
	deck, err := parseAnkiText("Pets", "pets.csv", gbBytes)
	if err != nil {
		t.Fatal(err)
	}
	if len(deck.Cards) != 2 || deck.Cards[0].Fields[1] != "猫" || deck.Cards[1].Fields[1] != "狗" {
		t.Fatalf("GB18030 CSV parse mismatch: %#v", deck.Cards)
	}
}

func TestParseAnkiBrokenQuoteFallback(t *testing.T) {
	input := "word1\tmeaning 1\n\"unclosed\tmeaning 2\nword3\tmeaning 3\n"
	deck, err := parseAnkiText("Broken", "broken.txt", []byte(input))
	if err != nil {
		t.Fatal(err)
	}
	if len(deck.Cards) < 2 {
		t.Fatalf("fallback should still recover lines, got %d", len(deck.Cards))
	}
}

func TestScanDeckFiles(t *testing.T) {
	dir := t.TempDir()
	for _, name := range []string{"CET4.txt", "JLPT.tsv", "notes.csv", ".hidden.txt", "readme.md"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte("a\tb\n"), 0644); err != nil {
			t.Fatal(err)
		}
	}
	decks, err := scanDeckFiles(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(decks) != 3 {
		t.Fatalf("expected 3 deck files, got %d: %#v", len(decks), decks)
	}
	if decks[0].Name != "CET4" || decks[1].Name != "JLPT" || decks[2].Name != "notes" {
		t.Fatalf("unexpected sorted deck names: %#v", decks)
	}
}
