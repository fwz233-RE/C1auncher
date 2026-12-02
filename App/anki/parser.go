package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/csv"
	"encoding/hex"
	"errors"
	"fmt"
	"html"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode/utf16"
	"unicode/utf8"

	"golang.org/x/text/encoding/simplifiedchinese"
)

const maxDeckFileBytes = 16 * 1024 * 1024

// DeckFile describes a discoverable TXT/TSV/CSV deck under /storage/mtp/Anki.
type DeckFile struct {
	Key     string
	Name    string
	Path    string
	Size    int64
	ModTime time.Time
}

// Card is one parsed flashcard note from an Anki plain-text export.
type Card struct {
	ID     string
	Fields []string
	Tags   string
}

// ParsedDeck contains all cards and column metadata parsed from one deck file.
type ParsedDeck struct {
	Name    string
	Path    string
	Columns []string
	MaxCols int
	Cards   []Card
}

// scanDeckFiles discovers supported text deck files in decksDir (non-recursive).
func scanDeckFiles(decksDir string) ([]DeckFile, error) {
	entries, err := os.ReadDir(decksDir)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, nil
		}
		return nil, err
	}
	var decks []DeckFile
	for _, entry := range entries {
		if entry.IsDir() {
			continue
		}
		name := entry.Name()
		if strings.HasPrefix(name, ".") {
			continue
		}
		ext := strings.ToLower(filepath.Ext(name))
		if ext != ".txt" && ext != ".tsv" && ext != ".csv" {
			continue
		}
		info, err := entry.Info()
		if err != nil || !info.Mode().IsRegular() {
			continue
		}
		displayName := strings.TrimSuffix(name, filepath.Ext(name))
		if strings.TrimSpace(displayName) == "" {
			displayName = name
		}
		decks = append(decks, DeckFile{
			Key:     deckStorageKey(name),
			Name:    displayName,
			Path:    filepath.Join(decksDir, name),
			Size:    info.Size(),
			ModTime: info.ModTime(),
		})
	}
	sort.Slice(decks, func(i, j int) bool {
		li, lj := strings.ToLower(decks[i].Name), strings.ToLower(decks[j].Name)
		if li != lj {
			return li < lj
		}
		return decks[i].Path < decks[j].Path
	})
	return decks, nil
}

func deckStorageKey(filename string) string {
	sum := sha256.Sum256([]byte(strings.ToLower(strings.TrimSpace(filename))))
	return hex.EncodeToString(sum[:8])
}

// loadDeckFile reads and parses an Anki-exported TXT/TSV/CSV file.
func loadDeckFile(path string) (*ParsedDeck, error) {
	info, err := os.Stat(path)
	if err != nil {
		return nil, err
	}
	if info.Size() > maxDeckFileBytes {
		return nil, fmt.Errorf("词库文件过大（超过 %d MiB）", maxDeckFileBytes/(1024*1024))
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	name := strings.TrimSuffix(filepath.Base(path), filepath.Ext(path))
	deck, err := parseAnkiText(name, path, raw)
	if err != nil {
		return nil, err
	}
	return deck, nil
}

type ankiHeaders struct {
	separator   rune
	hasSep      bool
	htmlMode    bool
	hasHTML     bool
	columns     []string
	guidCol     int // 0-based, -1 if unset
	notetypeCol int
	deckCol     int
	tagsCol     int
}

func parseAnkiText(name, path string, raw []byte) (*ParsedDeck, error) {
	text := decodeDeckBytes(raw)
	text = strings.ReplaceAll(text, "\r\n", "\n")
	text = strings.ReplaceAll(text, "\r", "\n")

	hdr := ankiHeaders{
		separator:   '\t',
		guidCol:     -1,
		notetypeCol: -1,
		deckCol:     -1,
		tagsCol:     -1,
	}

	// Consume leading # metadata directives (Anki 2.1.54+ plain-text export format).
	bodyStart := 0
	for bodyStart < len(text) {
		nl := strings.IndexByte(text[bodyStart:], '\n')
		var line string
		var nextPos int
		if nl < 0 {
			line = text[bodyStart:]
			nextPos = len(text)
		} else {
			line = text[bodyStart : bodyStart+nl]
			nextPos = bodyStart + nl + 1
		}
		trimmed := strings.TrimSpace(line)
		if trimmed == "" {
			bodyStart = nextPos
			continue
		}
		if strings.HasPrefix(trimmed, "#") {
			parseHeaderDirective(trimmed[1:], &hdr)
			bodyStart = nextPos
			continue
		}
		break
	}

	body := text[bodyStart:]
	if !hdr.hasSep {
		hdr.separator = detectSeparator(path, body)
	}

	records := parseDelimitedRecords(body, hdr.separator)
	if len(records) == 0 {
		return &ParsedDeck{Name: name, Path: path}, nil
	}

	// Resolve column index list for content fields (excluding metadata-only columns).
	skipCols := map[int]bool{}
	if hdr.guidCol >= 0 {
		skipCols[hdr.guidCol] = true
	}
	if hdr.notetypeCol >= 0 {
		skipCols[hdr.notetypeCol] = true
	}
	if hdr.deckCol >= 0 {
		skipCols[hdr.deckCol] = true
	}
	if hdr.tagsCol >= 0 {
		skipCols[hdr.tagsCol] = true
	}

	var contentColNames []string
	if len(hdr.columns) > 0 {
		for idx, colName := range hdr.columns {
			if skipCols[idx] {
				continue
			}
			contentColNames = append(contentColNames, colName)
		}
	}

	seenIDs := make(map[string]int, len(records))
	cards := make([]Card, 0, len(records))
	maxCols := 0

	for _, rec := range records {
		if allFieldsBlank(rec) {
			continue
		}
		var guid string
		if hdr.guidCol >= 0 && hdr.guidCol < len(rec) {
			guid = strings.TrimSpace(rec[hdr.guidCol])
		}
		var tags string
		if hdr.tagsCol >= 0 && hdr.tagsCol < len(rec) {
			tags = strings.TrimSpace(rec[hdr.tagsCol])
		}

		fields := make([]string, 0, len(rec))
		for idx, rawField := range rec {
			if skipCols[idx] {
				continue
			}
			cleaned := cleanFieldText(rawField, hdr.htmlMode, hdr.hasHTML)
			fields = append(fields, cleaned)
		}
		// Trim trailing empty fields that come from ragged rows, keeping at least 1.
		for len(fields) > 1 && fields[len(fields)-1] == "" {
			fields = fields[:len(fields)-1]
		}
		if allFieldsBlank(fields) {
			continue
		}
		if len(fields) > maxCols {
			maxCols = len(fields)
		}

		baseID := computeBaseCardID(guid, fields)
		seenIDs[baseID]++
		cardID := baseID
		if seenIDs[baseID] > 1 {
			cardID = fmt.Sprintf("%s#%d", baseID, seenIDs[baseID])
		}
		cards = append(cards, Card{
			ID:     cardID,
			Fields: fields,
			Tags:   tags,
		})
	}

	if maxCols == 0 && len(cards) > 0 {
		maxCols = 1
	}
	for len(contentColNames) < maxCols {
		contentColNames = append(contentColNames, fmt.Sprintf("列%d", len(contentColNames)+1))
	}

	return &ParsedDeck{
		Name:    name,
		Path:    path,
		Columns: contentColNames,
		MaxCols: maxCols,
		Cards:   cards,
	}, nil
}

func decodeDeckBytes(raw []byte) string {
	// UTF-8 BOM
	if bytes.HasPrefix(raw, []byte{0xEF, 0xBB, 0xBF}) {
		raw = raw[3:]
		if utf8.Valid(raw) {
			return string(raw)
		}
	}
	// UTF-16LE BOM
	if len(raw) >= 2 && raw[0] == 0xFF && raw[1] == 0xFE {
		return decodeUTF16(raw[2:], true)
	}
	// UTF-16BE BOM
	if len(raw) >= 2 && raw[0] == 0xFE && raw[1] == 0xFF {
		return decodeUTF16(raw[2:], false)
	}
	if utf8.Valid(raw) {
		return string(raw)
	}
	if decoded, err := simplifiedchinese.GB18030.NewDecoder().Bytes(raw); err == nil {
		return string(decoded)
	}
	return string(bytes.ToValidUTF8(raw, []byte("")))
}

func decodeUTF16(data []byte, littleEndian bool) string {
	pairs := len(data) / 2
	u16 := make([]uint16, pairs)
	for i := 0; i < pairs; i++ {
		if littleEndian {
			u16[i] = uint16(data[2*i]) | uint16(data[2*i+1])<<8
		} else {
			u16[i] = uint16(data[2*i])<<8 | uint16(data[2*i+1])
		}
	}
	return string(utf16.Decode(u16))
}

func parseHeaderDirective(directive string, hdr *ankiHeaders) {
	colon := strings.IndexByte(directive, ':')
	if colon < 0 {
		return
	}
	key := strings.ToLower(strings.TrimSpace(directive[:colon]))
	val := strings.TrimSpace(directive[colon+1:])
	switch key {
	case "separator":
		if sep, ok := parseSeparatorName(val); ok {
			hdr.separator = sep
			hdr.hasSep = true
		}
	case "html":
		lower := strings.ToLower(val)
		if lower == "true" || lower == "1" || lower == "yes" {
			hdr.htmlMode = true
			hdr.hasHTML = true
		} else if lower == "false" || lower == "0" || lower == "no" {
			hdr.htmlMode = false
			hdr.hasHTML = true
		}
	case "columns":
		sep := hdr.separator
		if !hdr.hasSep {
			sep = '\t'
		}
		parts := strings.Split(val, string(sep))
		if len(parts) == 1 && strings.Contains(val, "\t") {
			parts = strings.Split(val, "\t")
		}
		hdr.columns = make([]string, 0, len(parts))
		for _, p := range parts {
			hdr.columns = append(hdr.columns, strings.TrimSpace(p))
		}
	case "guid column":
		if n, err := strconv.Atoi(val); err == nil && n >= 1 {
			hdr.guidCol = n - 1
		}
	case "notetype column":
		if n, err := strconv.Atoi(val); err == nil && n >= 1 {
			hdr.notetypeCol = n - 1
		}
	case "deck column":
		if n, err := strconv.Atoi(val); err == nil && n >= 1 {
			hdr.deckCol = n - 1
		}
	case "tags column":
		if n, err := strconv.Atoi(val); err == nil && n >= 1 {
			hdr.tagsCol = n - 1
		}
	}
}

func parseSeparatorName(val string) (rune, bool) {
	switch strings.ToLower(strings.TrimSpace(val)) {
	case "tab", "\\t":
		return '\t', true
	case "comma":
		return ',', true
	case "semicolon":
		return ';', true
	case "space":
		return ' ', true
	case "pipe":
		return '|', true
	case "colon":
		return ':', true
	}
	runes := []rune(val)
	if len(runes) == 1 {
		return runes[0], true
	}
	return 0, false
}

func detectSeparator(path, body string) rune {
	firstLine := body
	if nl := strings.IndexByte(body, '\n'); nl >= 0 {
		firstLine = body[:nl]
	}
	if strings.ContainsRune(firstLine, '\t') {
		return '\t'
	}
	ext := strings.ToLower(filepath.Ext(path))
	if ext == ".csv" && strings.ContainsRune(firstLine, ',') {
		return ','
	}
	if strings.ContainsRune(firstLine, ';') && !strings.ContainsRune(firstLine, ',') {
		return ';'
	}
	if strings.ContainsRune(firstLine, ',') {
		return ','
	}
	return '\t'
}

func parseDelimitedRecords(body string, sep rune) [][]string {
	if strings.TrimSpace(body) == "" {
		return nil
	}
	reader := csv.NewReader(strings.NewReader(body))
	reader.Comma = sep
	reader.FieldsPerRecord = -1
	reader.LazyQuotes = true

	var records [][]string
	for {
		rec, err := reader.Read()
		if errors.Is(err, io.EOF) {
			return records
		}
		if err != nil {
			// Fallback to safe line-by-line splitting if a file has broken quotes.
			return splitLinesFallback(body, sep)
		}
		records = append(records, rec)
	}
}

func splitLinesFallback(body string, sep rune) [][]string {
	lines := strings.Split(body, "\n")
	sepStr := string(sep)
	records := make([][]string, 0, len(lines))
	for _, line := range lines {
		if strings.TrimSpace(line) == "" {
			continue
		}
		parts := strings.Split(line, sepStr)
		for i, p := range parts {
			if len(p) >= 2 && p[0] == '"' && p[len(p)-1] == '"' {
				parts[i] = strings.ReplaceAll(p[1:len(p)-1], `""`, `"`)
			}
		}
		records = append(records, parts)
	}
	return records
}

var (
	reSoundTag   = regexp.MustCompile(`(?i)\[(?:sound|anki:play):[^\]]+\]`)
	reStyleBlock = regexp.MustCompile(`(?is)<(style|script)\b[^>]*>.*?</(style|script)>`)
	reBreakTag   = regexp.MustCompile(`(?i)<\s*(?:br\s*/?|/\s*(?:div|p|li|tr|h[1-6]))\s*>`)
	reHTMLTag    = regexp.MustCompile(`</?[a-zA-Z][^>]*>`)
	reLooksHTML  = regexp.MustCompile(`(?i)<(?:br|div|p|span|b|i|u|font|ul|ol|li|img|table|tr|td|strong|em)\b|&(?:nbsp|amp|lt|gt|quot);`)
)

func cleanFieldText(raw string, htmlMode, hasHTML bool) string {
	s := reSoundTag.ReplaceAllString(raw, "")
	shouldCleanHTML := htmlMode || (!hasHTML && reLooksHTML.MatchString(s))
	if shouldCleanHTML {
		s = reStyleBlock.ReplaceAllString(s, "")
		s = reBreakTag.ReplaceAllString(s, "\n")
		s = reHTMLTag.ReplaceAllString(s, "")
		s = html.UnescapeString(s)
	}
	s = strings.ReplaceAll(s, "\u00a0", " ")
	lines := strings.Split(s, "\n")
	cleaned := make([]string, 0, len(lines))
	blankRun := 0
	for _, line := range lines {
		trimmed := strings.TrimSpace(line)
		if trimmed == "" {
			if len(cleaned) == 0 {
				continue
			}
			blankRun++
			if blankRun <= 1 {
				cleaned = append(cleaned, "")
			}
			continue
		}
		blankRun = 0
		cleaned = append(cleaned, trimmed)
	}
	for len(cleaned) > 0 && cleaned[len(cleaned)-1] == "" {
		cleaned = cleaned[:len(cleaned)-1]
	}
	return strings.Join(cleaned, "\n")
}

func allFieldsBlank(fields []string) bool {
	for _, f := range fields {
		if strings.TrimSpace(f) != "" {
			return false
		}
	}
	return true
}

func computeBaseCardID(guid string, fields []string) string {
	key := ""
	if guid != "" {
		key = "guid:" + guid
	} else {
		for _, f := range fields {
			if strings.TrimSpace(f) != "" {
				key = "f0:" + normalizeKey(f)
				break
			}
		}
	}
	sum := sha256.Sum256([]byte(key))
	return hex.EncodeToString(sum[:8])
}

func normalizeKey(s string) string {
	return strings.ToLower(strings.Join(strings.Fields(s), " "))
}
